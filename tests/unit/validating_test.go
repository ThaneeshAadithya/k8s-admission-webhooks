// Package unit contains unit tests for the validating webhook handler.
// No Kubernetes cluster required — tests inject fake pods directly.
package unit

import (
	"encoding/json"
	"testing"

	"go.uber.org/zap/zaptest"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/YOUR_ORG/k8s-admission-webhooks/pkg/config"
	"github.com/YOUR_ORG/k8s-admission-webhooks/pkg/metrics"
	"github.com/YOUR_ORG/k8s-admission-webhooks/pkg/webhooks/validating"
)

func newTestConfig() *config.Config {
	return &config.Config{
		AllowedRegistries: []string{
			"ECR.dkr.ecr.us-east-1.amazonaws.com",
			"registry.k8s.io",
		},
		RequiredLabels:   []string{"app", "owner"},
		ExemptNamespaces: []string{"kube-system", "monitoring"},
		DryRun:           false,
	}
}

func newHandler(t *testing.T) *validating.Handler {
	t.Helper()
	return validating.NewHandler(
		newTestConfig(),
		zaptest.NewLogger(t),
		metrics.New(),
	)
}

func makeAdmissionRequest(t *testing.T, pod *corev1.Pod) *admissionv1.AdmissionRequest {
	t.Helper()
	podBytes, err := json.Marshal(pod)
	require.NoError(t, err)
	return &admissionv1.AdmissionRequest{
		UID:      k8stypes.UID("test-uid"),
		Resource: metav1.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"},
		Namespace: pod.Namespace,
		Name:     pod.Name,
		Object:   runtime.RawExtension{Raw: podBytes},
	}
}

func compliantPod() *corev1.Pod {
	falseVal := false
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "compliant-pod",
			Namespace: "backend",
			Labels:    map[string]string{"app": "my-app", "owner": "platform-team"},
		},
		Spec: corev1.PodSpec{
			SecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot: boolPtr(true),
				RunAsUser:    int64Ptr(1000),
			},
			Containers: []corev1.Container{{
				Name:  "app",
				Image: "ECR.dkr.ecr.us-east-1.amazonaws.com/my-app:v1.0.0",
				SecurityContext: &corev1.SecurityContext{
					Privileged:               &falseVal,
					AllowPrivilegeEscalation: &falseVal,
					ReadOnlyRootFilesystem:   boolPtr(true),
				},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("100m"),
						corev1.ResourceMemory: resource.MustParse("128Mi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("500m"),
						corev1.ResourceMemory: resource.MustParse("512Mi"),
					},
				},
			}},
		},
	}
}

// ── Tests: ALLOW cases ────────────────────────────────────────────────────────

func TestValidating_AllowsCompliantPod(t *testing.T) {
	h := newHandler(t)
	req := makeAdmissionRequest(t, compliantPod())
	resp := h.Handle(req)
	assert.True(t, resp.Allowed, "Compliant pod should be allowed. Got: %s", resp.Result.Message)
}

func TestValidating_AllowsExemptNamespace(t *testing.T) {
	h := newHandler(t)
	pod := compliantPod()
	pod.Namespace = "kube-system"  // Exempt
	pod.Labels = nil               // Would normally fail required-labels check
	req := makeAdmissionRequest(t, pod)
	resp := h.Handle(req)
	assert.True(t, resp.Allowed, "kube-system pods should be exempt from all checks")
}

// ── Tests: DENY cases ─────────────────────────────────────────────────────────

func TestValidating_DeniesNoResourceLimits(t *testing.T) {
	h := newHandler(t)
	pod := compliantPod()
	pod.Spec.Containers[0].Resources = corev1.ResourceRequirements{}   // No resources at all
	req := makeAdmissionRequest(t, pod)
	resp := h.Handle(req)
	assert.False(t, resp.Allowed, "Pod with no resource limits should be rejected")
	assert.Contains(t, resp.Result.Message, "no resource limits")
}

func TestValidating_DeniesNoCPULimit(t *testing.T) {
	h := newHandler(t)
	pod := compliantPod()
	pod.Spec.Containers[0].Resources = corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m")},
		Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("512Mi")},
		// Missing CPU limit
	}
	req := makeAdmissionRequest(t, pod)
	resp := h.Handle(req)
	assert.False(t, resp.Allowed, "Pod with no CPU limit should be rejected")
	assert.Contains(t, resp.Result.Message, "CPU limit")
}

func TestValidating_DeniesPrivilegedContainer(t *testing.T) {
	h := newHandler(t)
	pod := compliantPod()
	trueVal := true
	pod.Spec.Containers[0].SecurityContext.Privileged = &trueVal
	req := makeAdmissionRequest(t, pod)
	resp := h.Handle(req)
	assert.False(t, resp.Allowed, "Privileged container should be rejected")
	assert.Contains(t, resp.Result.Message, "privileged")
}

func TestValidating_DeniesUnapprovedRegistry(t *testing.T) {
	h := newHandler(t)
	pod := compliantPod()
	pod.Spec.Containers[0].Image = "docker.io/someuser/malicious:latest"
	req := makeAdmissionRequest(t, pod)
	resp := h.Handle(req)
	assert.False(t, resp.Allowed, "Image from unapproved registry should be rejected")
	assert.Contains(t, resp.Result.Message, "unapproved registry")
}

func TestValidating_DeniesMissingRequiredLabels(t *testing.T) {
	h := newHandler(t)
	pod := compliantPod()
	pod.Labels = map[string]string{"app": "my-app"}  // Missing "owner"
	req := makeAdmissionRequest(t, pod)
	resp := h.Handle(req)
	assert.False(t, resp.Allowed, "Pod missing required labels should be rejected")
	assert.Contains(t, resp.Result.Message, "owner")
}

func TestValidating_DeniesRootUser(t *testing.T) {
	h := newHandler(t)
	pod := compliantPod()
	pod.Spec.SecurityContext.RunAsUser = int64Ptr(0)   // root
	req := makeAdmissionRequest(t, pod)
	resp := h.Handle(req)
	assert.False(t, resp.Allowed, "Pod running as root should be rejected")
	assert.Contains(t, resp.Result.Message, "root")
}

func TestValidating_AllowsRootWithAnnotation(t *testing.T) {
	h := newHandler(t)
	pod := compliantPod()
	pod.Spec.SecurityContext.RunAsUser = int64Ptr(0)
	pod.Annotations = map[string]string{"admission.io/allow-root": "true"}
	req := makeAdmissionRequest(t, pod)
	resp := h.Handle(req)
	assert.True(t, resp.Allowed, "Root should be allowed when opt-in annotation is present")
}

func TestValidating_DeniesHostPID(t *testing.T) {
	h := newHandler(t)
	pod := compliantPod()
	pod.Spec.HostPID = true
	req := makeAdmissionRequest(t, pod)
	resp := h.Handle(req)
	assert.False(t, resp.Allowed, "hostPID should be rejected")
	assert.Contains(t, resp.Result.Message, "hostPID")
}

func TestValidating_DeniesHostNetwork(t *testing.T) {
	h := newHandler(t)
	pod := compliantPod()
	pod.Spec.HostNetwork = true
	req := makeAdmissionRequest(t, pod)
	resp := h.Handle(req)
	assert.False(t, resp.Allowed, "hostNetwork should be rejected")
}

func TestValidating_DeniesAllowPrivilegeEscalation(t *testing.T) {
	h := newHandler(t)
	pod := compliantPod()
	trueVal := true
	pod.Spec.Containers[0].SecurityContext.AllowPrivilegeEscalation = &trueVal
	req := makeAdmissionRequest(t, pod)
	resp := h.Handle(req)
	assert.False(t, resp.Allowed, "allowPrivilegeEscalation: true should be rejected")
}

func TestValidating_DryRunLogsButAllows(t *testing.T) {
	cfg := newTestConfig()
	cfg.DryRun = true
	h := validating.NewHandler(cfg, zaptest.NewLogger(t), metrics.New())

	pod := compliantPod()
	pod.Spec.Containers[0].Resources = corev1.ResourceRequirements{}  // Would normally deny

	req := makeAdmissionRequest(t, pod)
	resp := h.Handle(req)
	assert.True(t, resp.Allowed, "DryRun mode should allow all pods regardless of violations")
}

func TestValidating_CollectsAllViolations(t *testing.T) {
	// Pod with multiple violations — response should contain ALL of them
	h := newHandler(t)
	pod := compliantPod()
	pod.Labels = map[string]string{}  // Missing required labels
	pod.Spec.Containers[0].Resources = corev1.ResourceRequirements{}  // No limits
	pod.Spec.Containers[0].Image = "docker.io/bad/image:latest"  // Bad registry
	trueVal := true
	pod.Spec.Containers[0].SecurityContext.Privileged = &trueVal  // Privileged

	req := makeAdmissionRequest(t, pod)
	resp := h.Handle(req)
	assert.False(t, resp.Allowed)

	// All violations should be in the message — not just the first one
	assert.Contains(t, resp.Result.Message, "labels")
	assert.Contains(t, resp.Result.Message, "limit")
	assert.Contains(t, resp.Result.Message, "registry")
	assert.Contains(t, resp.Result.Message, "privileged")
}

// ── Helpers ───────────────────────────────────────────────────────────────────
func boolPtr(b bool) *bool   { return &b }
func int64Ptr(i int64) *int64 { return &i }
