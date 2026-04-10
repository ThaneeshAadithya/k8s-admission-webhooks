// Package mutating implements the mutating admission webhook.
package mutating

import (
	"encoding/json"
	"fmt"
	"strings"

	"go.uber.org/zap"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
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

// JSONPatch is a single JSON Patch operation (RFC 6902).
type JSONPatch struct {
	Op    string      `json:"op"`
	Path  string      `json:"path"`
	Value interface{} `json:"value,omitempty"`
}

// Handler implements the mutating admission webhook.
type Handler struct {
	cfg    *config.Config
	logger *zap.Logger
	m      *metrics.Metrics
}

// NewHandler creates a new mutating webhook handler.
func NewHandler(cfg *config.Config, logger *zap.Logger, m *metrics.Metrics) *Handler {
	return &Handler{cfg: cfg, logger: logger, m: m}
}

// Handle processes an AdmissionRequest and returns an AdmissionResponse with patches.
func (h *Handler) Handle(req *admissionv1.AdmissionRequest) *admissionv1.AdmissionResponse {
	h.logger.Debug("Mutating webhook invoked",
		zap.String("namespace", req.Namespace),
		zap.String("name", req.Name),
		zap.String("operation", string(req.Operation)),
	)

	if req.Resource != (metav1.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}) {
		return allowResponse(req.UID, "not a pod")
	}

	if h.cfg.IsExemptNamespace(req.Namespace) {
		return allowResponse(req.UID, "exempt namespace")
	}

	var pod corev1.Pod
	if _, _, err := deserializer.Decode(req.Object.Raw, nil, &pod); err != nil {
		return errorResponse(req.UID, fmt.Sprintf("failed to decode pod: %v", err))
	}

	var patches []JSONPatch
	patches = append(patches, h.patchDefaultLabels(&pod)...)
	patches = append(patches, h.patchImagePullPolicy(&pod)...)
	patches = append(patches, h.patchDefaultResources(&pod)...)
	patches = append(patches, h.patchDownwardAPIEnv(&pod)...)
	patches = append(patches, h.patchSidecarInjection(&pod)...)

	if len(patches) == 0 {
		h.m.MutationsTotal.WithLabelValues("no-op", req.Namespace).Inc()
		return allowResponse(req.UID, "no mutations needed")
	}

	patchBytes, err := json.Marshal(patches)
	if err != nil {
		return errorResponse(req.UID, fmt.Sprintf("failed to marshal patches: %v", err))
	}

	h.logger.Info("Mutating pod",
		zap.String("namespace", req.Namespace),
		zap.String("name", req.Name),
		zap.Int("patchCount", len(patches)),
	)
	h.m.MutationsTotal.WithLabelValues("patched", req.Namespace).Inc()

	patchType := admissionv1.PatchTypeJSONPatch
	return &admissionv1.AdmissionResponse{
		UID:       req.UID,
		Allowed:   true,
		Patch:     patchBytes,
		PatchType: &patchType,
	}
}

func (h *Handler) patchDefaultLabels(pod *corev1.Pod) []JSONPatch {
	var patches []JSONPatch
	if pod.Labels == nil {
		patches = append(patches, JSONPatch{Op: "add", Path: "/metadata/labels", Value: map[string]string{}})
	}
	defaults := map[string]string{
		"webhook.admission.io/managed-by":      "k8s-admission-webhooks",
		"webhook.admission.io/webhook-version": "v1",
	}
	for k, v := range defaults {
		if _, exists := pod.Labels[k]; !exists {
			escaped := strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), "/", "~1")
			patches = append(patches, JSONPatch{Op: "add", Path: fmt.Sprintf("/metadata/labels/%s", escaped), Value: v})
		}
	}
	return patches
}

func (h *Handler) patchImagePullPolicy(pod *corev1.Pod) []JSONPatch {
	var patches []JSONPatch
	for i, c := range pod.Spec.Containers {
		if shouldSetAlwaysPull(c.Image) && c.ImagePullPolicy != corev1.PullAlways {
			patches = append(patches, JSONPatch{
				Op:    "replace",
				Path:  fmt.Sprintf("/spec/containers/%d/imagePullPolicy", i),
				Value: string(corev1.PullAlways),
			})
		}
	}
	return patches
}

func (h *Handler) patchDefaultResources(pod *corev1.Pod) []JSONPatch {
	var patches []JSONPatch
	d := h.cfg.DefaultResources
	for i, c := range pod.Spec.Containers {
		if c.Resources.Requests == nil && c.Resources.Limits == nil {
			patches = append(patches, JSONPatch{
				Op:   "add",
				Path: fmt.Sprintf("/spec/containers/%d/resources", i),
				Value: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse(d.CPURequest),
						corev1.ResourceMemory: resource.MustParse(d.MemoryRequest),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse(d.CPULimit),
						corev1.ResourceMemory: resource.MustParse(d.MemoryLimit),
					},
				},
			})
		}
	}
	return patches
}

func (h *Handler) patchDownwardAPIEnv(pod *corev1.Pod) []JSONPatch {
	var patches []JSONPatch
	vars := []corev1.EnvVar{
		{Name: "POD_NAME", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"}}},
		{Name: "POD_NAMESPACE", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.namespace"}}},
	}
	for i, c := range pod.Spec.Containers {
		has := false
		for _, e := range c.Env {
			if e.Name == "POD_NAME" { has = true; break }
		}
		if has { continue }
		if c.Env == nil {
			patches = append(patches, JSONPatch{Op: "add", Path: fmt.Sprintf("/spec/containers/%d/env", i), Value: []corev1.EnvVar{}})
		}
		for _, v := range vars {
			patches = append(patches, JSONPatch{Op: "add", Path: fmt.Sprintf("/spec/containers/%d/env/-", i), Value: v})
		}
	}
	return patches
}

func (h *Handler) patchSidecarInjection(pod *corev1.Pod) []JSONPatch {
	if !h.cfg.SidecarInjection.Enabled { return nil }
	if pod.Annotations["sidecar.admission.io/inject"] != "true" { return nil }
	for _, c := range pod.Spec.Containers {
		if c.Name == h.cfg.SidecarInjection.Name { return nil }
	}
	sc := h.cfg.SidecarInjection
	h.m.SidecarInjections.WithLabelValues(pod.Namespace).Inc()
	return []JSONPatch{{
		Op:   "add",
		Path: "/spec/containers/-",
		Value: corev1.Container{
			Name: sc.Name, Image: sc.Image, ImagePullPolicy: corev1.PullAlways,
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(sc.CPURequest), corev1.ResourceMemory: resource.MustParse(sc.MemoryRequest)},
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(sc.CPULimit), corev1.ResourceMemory: resource.MustParse(sc.MemoryLimit)},
			},
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: boolPtr(false),
				ReadOnlyRootFilesystem:   boolPtr(true),
				RunAsNonRoot:             boolPtr(true),
			},
		},
	}}
}

func shouldSetAlwaysPull(image string) bool {
	if !strings.Contains(image, ":") { return true }
	parts := strings.SplitN(image, ":", 2)
	return parts[len(parts)-1] == "latest"
}

func allowResponse(uid k8stypes.UID, reason string) *admissionv1.AdmissionResponse {
	return &admissionv1.AdmissionResponse{UID: uid, Allowed: true, Result: &metav1.Status{Message: reason}}
}
func errorResponse(uid k8stypes.UID, msg string) *admissionv1.AdmissionResponse {
	return &admissionv1.AdmissionResponse{UID: uid, Allowed: false, Result: &metav1.Status{Code: 500, Message: msg}}
}
func boolPtr(b bool) *bool  { return &b }
