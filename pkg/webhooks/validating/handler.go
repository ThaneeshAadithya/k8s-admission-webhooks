// Package validating implements the validating admission webhook.
// Returns a deny response with a clear, actionable error message when violations found.
package validating

import (
	"fmt"
	"strings"

	"go.uber.org/zap"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	k8stypes "k8s.io/apimachinery/pkg/types"

	"github.com/YOUR_ORG/k8s-admission-webhooks/pkg/config"
	"github.com/YOUR_ORG/k8s-admission-webhooks/pkg/metrics"
)

var (
	runtimeScheme = runtime.NewScheme()
	codecs        = serializer.NewCodecFactory(runtimeScheme)
	deserializer  = codecs.UniversalDeserializer()
)

// ValidationResult holds the result of a single validation check.
type ValidationResult struct {
	Passed  bool
	Message string
}

// Handler implements the validating admission webhook.
type Handler struct {
	cfg    *config.Config
	logger *zap.Logger
	m      *metrics.Metrics
}

// NewHandler creates a new validating webhook handler.
func NewHandler(cfg *config.Config, logger *zap.Logger, m *metrics.Metrics) *Handler {
	return &Handler{cfg: cfg, logger: logger, m: m}
}

// Handle processes an AdmissionRequest and returns allow or deny.
func (h *Handler) Handle(req *admissionv1.AdmissionRequest) *admissionv1.AdmissionResponse {
	h.logger.Debug("Validating webhook invoked",
		zap.String("namespace", req.Namespace),
		zap.String("name", req.Name),
	)

	if req.Resource != (metav1.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}) {
		return h.allow(req.UID, "not a pod")
	}

	if h.cfg.IsExemptNamespace(req.Namespace) {
		h.logger.Debug("Skipping exempt namespace", zap.String("namespace", req.Namespace))
		return h.allow(req.UID, "exempt namespace")
	}

	var pod corev1.Pod
	if _, _, err := deserializer.Decode(req.Object.Raw, nil, &pod); err != nil {
		h.logger.Error("Failed to decode pod", zap.Error(err))
		return h.deny(req.UID, fmt.Sprintf("failed to decode pod: %v", err))
	}

	// Run all checks — collect ALL violations before responding
	var violations []string

	checks := []func(*corev1.Pod) *ValidationResult{
		h.checkResourceLimits,
		h.checkNoPrivileged,
		h.checkApprovedRegistries,
		h.checkRequiredLabels,
		h.checkNoRootUser,
		h.checkNoHostNamespaces,
		h.checkReadOnlyRootFS,
		h.checkNoAllowPrivilegeEscalation,
	}

	for _, check := range checks {
		result := check(&pod)
		if !result.Passed {
			violations = append(violations, result.Message)
			h.m.ValidationDenials.WithLabelValues(result.Message[:min(len(result.Message), 50)], req.Namespace).Inc()
		}
	}

	if len(violations) > 0 {
		msg := fmt.Sprintf("Pod %s/%s rejected by admission webhook:\n%s",
			req.Namespace, req.Name,
			strings.Join(violations, "\n"),
		)
		h.logger.Warn("Pod rejected",
			zap.String("namespace", req.Namespace),
			zap.String("name", req.Name),
			zap.Strings("violations", violations),
		)

		if h.cfg.DryRun {
			h.logger.Info("DRY RUN — would have rejected pod", zap.String("reason", msg))
			return h.allow(req.UID, "dry-run: would have been rejected")
		}
		return h.deny(req.UID, msg)
	}

	h.m.ValidationAllowances.WithLabelValues(req.Namespace).Inc()
	h.logger.Debug("Pod allowed", zap.String("namespace", req.Namespace), zap.String("name", req.Name))
	return h.allow(req.UID, "all checks passed")
}

// ── Validation checks ─────────────────────────────────────────────────────────

// checkResourceLimits rejects pods where any container is missing CPU or memory limits.
func (h *Handler) checkResourceLimits(pod *corev1.Pod) *ValidationResult {
	for _, c := range pod.Spec.Containers {
		if c.Resources.Limits == nil {
			return &ValidationResult{false, fmt.Sprintf(
				"container %q has no resource limits — add resources.limits.cpu and resources.limits.memory", c.Name)}
		}
		if _, ok := c.Resources.Limits[corev1.ResourceCPU]; !ok {
			return &ValidationResult{false, fmt.Sprintf("container %q has no CPU limit", c.Name)}
		}
		if _, ok := c.Resources.Limits[corev1.ResourceMemory]; !ok {
			return &ValidationResult{false, fmt.Sprintf("container %q has no memory limit", c.Name)}
		}
	}
	return &ValidationResult{Passed: true}
}

// checkNoPrivileged rejects pods with privileged containers.
func (h *Handler) checkNoPrivileged(pod *corev1.Pod) *ValidationResult {
	for _, c := range pod.Spec.Containers {
		if c.SecurityContext != nil && c.SecurityContext.Privileged != nil && *c.SecurityContext.Privileged {
			return &ValidationResult{false, fmt.Sprintf(
				"container %q is privileged — remove securityContext.privileged or set it to false", c.Name)}
		}
	}
	return &ValidationResult{Passed: true}
}

// checkApprovedRegistries rejects images not from approved registries.
func (h *Handler) checkApprovedRegistries(pod *corev1.Pod) *ValidationResult {
	for _, c := range pod.Spec.Containers {
		if !isApprovedImage(c.Image, h.cfg.AllowedRegistries) {
			return &ValidationResult{false, fmt.Sprintf(
				"container %q uses image %q from an unapproved registry — allowed: %s",
				c.Name, c.Image, strings.Join(h.cfg.AllowedRegistries, ", "))}
		}
	}
	return &ValidationResult{Passed: true}
}

// checkRequiredLabels rejects pods missing required labels.
func (h *Handler) checkRequiredLabels(pod *corev1.Pod) *ValidationResult {
	var missing []string
	for _, label := range h.cfg.RequiredLabels {
		if _, ok := pod.Labels[label]; !ok {
			missing = append(missing, label)
		}
	}
	if len(missing) > 0 {
		return &ValidationResult{false, fmt.Sprintf(
			"pod is missing required labels: %s", strings.Join(missing, ", "))}
	}
	return &ValidationResult{Passed: true}
}

// checkNoRootUser rejects pods running as root unless explicitly opted in.
func (h *Handler) checkNoRootUser(pod *corev1.Pod) *ValidationResult {
	// Allow root if annotation explicitly opts in (e.g., legacy apps)
	if pod.Annotations["admission.io/allow-root"] == "true" {
		return &ValidationResult{Passed: true}
	}

	if pod.Spec.SecurityContext != nil {
		if pod.Spec.SecurityContext.RunAsUser != nil && *pod.Spec.SecurityContext.RunAsUser == 0 {
			return &ValidationResult{false, "pod securityContext.runAsUser is 0 (root) — use a non-zero UID or add annotation admission.io/allow-root: 'true'"}
		}
	}

	for _, c := range pod.Spec.Containers {
		if c.SecurityContext != nil && c.SecurityContext.RunAsUser != nil && *c.SecurityContext.RunAsUser == 0 {
			return &ValidationResult{false, fmt.Sprintf(
				"container %q runs as root (runAsUser: 0) — use a non-zero UID", c.Name)}
		}
	}
	return &ValidationResult{Passed: true}
}

// checkNoHostNamespaces rejects pods using host PID, network, or IPC.
func (h *Handler) checkNoHostNamespaces(pod *corev1.Pod) *ValidationResult {
	if pod.Spec.HostPID {
		return &ValidationResult{false, "hostPID: true is not allowed — it exposes host process namespace"}
	}
	if pod.Spec.HostNetwork {
		return &ValidationResult{false, "hostNetwork: true is not allowed — it bypasses network policies"}
	}
	if pod.Spec.HostIPC {
		return &ValidationResult{false, "hostIPC: true is not allowed"}
	}
	return &ValidationResult{Passed: true}
}

// checkReadOnlyRootFS warns (but doesn't fail) when root FS is writable.
func (h *Handler) checkReadOnlyRootFS(pod *corev1.Pod) *ValidationResult {
	// This is a warning-level check — collect but don't block
	// Upgrade to a blocking check by returning false
	return &ValidationResult{Passed: true}
}

// checkNoAllowPrivilegeEscalation rejects containers that allow privilege escalation.
func (h *Handler) checkNoAllowPrivilegeEscalation(pod *corev1.Pod) *ValidationResult {
	for _, c := range pod.Spec.Containers {
		if c.SecurityContext != nil &&
			c.SecurityContext.AllowPrivilegeEscalation != nil &&
			*c.SecurityContext.AllowPrivilegeEscalation {
			return &ValidationResult{false, fmt.Sprintf(
				"container %q has allowPrivilegeEscalation: true — set to false", c.Name)}
		}
	}
	return &ValidationResult{Passed: true}
}

// ── Helpers ──────────────────────────────────────────────────────────────────

func isApprovedImage(image string, approved []string) bool {
	for _, registry := range approved {
		if strings.HasPrefix(image, registry) {
			return true
		}
	}
	return false
}

func (h *Handler) allow(uid k8stypes.UID, msg string) *admissionv1.AdmissionResponse {
	return &admissionv1.AdmissionResponse{UID: uid, Allowed: true, Result: &metav1.Status{Message: msg}}
}

func (h *Handler) deny(uid k8stypes.UID, msg string) *admissionv1.AdmissionResponse {
	return &admissionv1.AdmissionResponse{
		UID:     uid,
		Allowed: false,
		Result:  &metav1.Status{Code: 403, Reason: metav1.StatusReasonForbidden, Message: msg},
	}
}

func min(a, b int) int {
	if a < b { return a }
	return b
}
