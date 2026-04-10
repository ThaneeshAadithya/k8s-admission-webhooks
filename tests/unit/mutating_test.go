// Unit tests for the mutating webhook handler.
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
	"github.com/YOUR_ORG/k8s-admission-webhooks/pkg/webhooks/mutating"
)

func newMutatingHandler(t *testing.T) *mutating.Handler {
	t.Helper()
	cfg := &config.Config{
		AllowedRegistries: []string{"ECR.dkr.ecr.us-east-1.amazonaws.com"},
		RequiredLabels:    []string{"app"},
		DefaultResources: config.ResourceDefaults{
			CPURequest:    "100m",
			MemoryRequest: "128Mi",
			CPULimit:      "500m",
			MemoryLimit:   "512Mi",
		},
		SidecarInjection: config.SidecarConfig{
			Enabled:       true,
			Image:         "fluent/fluent-bit:2.0",
			Name:          "log-collector",
			CPURequest:    "10m",
			MemoryRequest: "20Mi",
			CPULimit:      "100m",
			MemoryLimit:   "100Mi",
		},
		ExemptNamespaces: []string{"kube-system"},
	}
	return mutating.NewHandler(cfg, zaptest.NewLogger(t), metrics.New())
}

func makeMinimalPod(name, namespace string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels:    map[string]string{"app": "test"},
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{
				Name:  "app",
				Image: "ECR.dkr.ecr.us-east-1.amazonaws.com/test:v1.0",
			}},
		},
	}
}

func makeMutatingRequest(t *testing.T, pod *corev1.Pod) *admissionv1.AdmissionRequest {
	t.Helper()
	raw, err := json.Marshal(pod)
	require.NoError(t, err)
	return &admissionv1.AdmissionRequest{
		UID:      k8stypes.UID("mutating-test-uid"),
		Resource: metav1.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"},
		Namespace: pod.Namespace,
		Name:     pod.Name,
		Object:   runtime.RawExtension{Raw: raw},
	}
}

func extractPatches(t *testing.T, resp *admissionv1.AdmissionResponse) []mutating.JSONPatch {
	t.Helper()
	if resp.Patch == nil {
		return nil
	}
	var patches []mutating.JSONPatch
	require.NoError(t, json.Unmarshal(resp.Patch, &patches))
	return patches
}

func TestMutating_AlwaysAllows(t *testing.T) {
	h := newMutatingHandler(t)
	pod := makeMinimalPod("test", "backend")
	resp := h.Handle(makeMutatingRequest(t, pod))
	assert.True(t, resp.Allowed, "Mutating webhook should never reject — only mutate")
}

func TestMutating_InjectsDefaultLabels(t *testing.T) {
	h := newMutatingHandler(t)
	pod := makeMinimalPod("test", "backend")
	resp := h.Handle(makeMutatingRequest(t, pod))
	patches := extractPatches(t, resp)

	hasLabelPatch := false
	for _, p := range patches {
		if p.Op == "add" && p.Path != "" {
			if p.Value == "k8s-admission-webhooks" {
				hasLabelPatch = true
			}
		}
	}
	assert.True(t, hasLabelPatch, "Should inject webhook management labels")
}

func TestMutating_SetsAlwaysPullForLatest(t *testing.T) {
	h := newMutatingHandler(t)
	pod := makeMinimalPod("test", "backend")
	pod.Spec.Containers[0].Image = "ECR.dkr.ecr.us-east-1.amazonaws.com/app:latest"
	resp := h.Handle(makeMutatingRequest(t, pod))
	patches := extractPatches(t, resp)

	hasImagePullPatch := false
	for _, p := range patches {
		if p.Path == "/spec/containers/0/imagePullPolicy" && p.Value == "Always" {
			hasImagePullPatch = true
		}
	}
	assert.True(t, hasImagePullPatch, "Should set imagePullPolicy: Always for latest tag")
}

func TestMutating_DoesNotOverrideExistingPullPolicy(t *testing.T) {
	h := newMutatingHandler(t)
	pod := makeMinimalPod("test", "backend")
	pod.Spec.Containers[0].Image = "ECR.dkr.ecr.us-east-1.amazonaws.com/app:v1.2.3"
	pod.Spec.Containers[0].ImagePullPolicy = corev1.PullIfNotPresent
	resp := h.Handle(makeMutatingRequest(t, pod))
	patches := extractPatches(t, resp)

	for _, p := range patches {
		assert.NotEqual(t, "/spec/containers/0/imagePullPolicy", p.Path,
			"Should not override imagePullPolicy for pinned image tags")
	}
}

func TestMutating_InjectsDefaultResources(t *testing.T) {
	h := newMutatingHandler(t)
	pod := makeMinimalPod("test", "backend")
	// No resources set on the container
	resp := h.Handle(makeMutatingRequest(t, pod))
	patches := extractPatches(t, resp)

	hasResourcePatch := false
	for _, p := range patches {
		if p.Path == "/spec/containers/0/resources" {
			hasResourcePatch = true
		}
	}
	assert.True(t, hasResourcePatch, "Should inject default resources when none set")
}

func TestMutating_DoesNotOverrideExistingResources(t *testing.T) {
	h := newMutatingHandler(t)
	pod := makeMinimalPod("test", "backend")
	pod.Spec.Containers[0].Resources = corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("50m")},
		Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("200m")},
	}
	resp := h.Handle(makeMutatingRequest(t, pod))
	patches := extractPatches(t, resp)

	for _, p := range patches {
		assert.NotEqual(t, "/spec/containers/0/resources", p.Path,
			"Should not override existing resource requests/limits")
	}
}

func TestMutating_InjectsDownwardAPIEnv(t *testing.T) {
	h := newMutatingHandler(t)
	pod := makeMinimalPod("test", "backend")
	resp := h.Handle(makeMutatingRequest(t, pod))
	patches := extractPatches(t, resp)

	var envPatches []mutating.JSONPatch
	for _, p := range patches {
		if p.Path == "/spec/containers/0/env/-" {
			envPatches = append(envPatches, p)
		}
	}
	assert.GreaterOrEqual(t, len(envPatches), 2, "Should inject at least POD_NAME and POD_NAMESPACE")
}

func TestMutating_InjectsSidecarWhenAnnotated(t *testing.T) {
	h := newMutatingHandler(t)
	pod := makeMinimalPod("test", "backend")
	pod.Annotations = map[string]string{"sidecar.admission.io/inject": "true"}
	resp := h.Handle(makeMutatingRequest(t, pod))
	patches := extractPatches(t, resp)

	hasSidecar := false
	for _, p := range patches {
		if p.Path == "/spec/containers/-" {
			hasSidecar = true
		}
	}
	assert.True(t, hasSidecar, "Should inject sidecar when annotation is present")
}

func TestMutating_DoesNotInjectSidecarWithoutAnnotation(t *testing.T) {
	h := newMutatingHandler(t)
	pod := makeMinimalPod("test", "backend")
	// No sidecar annotation
	resp := h.Handle(makeMutatingRequest(t, pod))
	patches := extractPatches(t, resp)

	for _, p := range patches {
		assert.NotEqual(t, "/spec/containers/-", p.Path,
			"Should NOT inject sidecar without annotation")
	}
}

func TestMutating_IsIdempotent_NoDoubleSidecar(t *testing.T) {
	h := newMutatingHandler(t)
	// Pod already has the sidecar (simulates second apply)
	pod := makeMinimalPod("test", "backend")
	pod.Annotations = map[string]string{"sidecar.admission.io/inject": "true"}
	pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{
		Name:  "log-collector",   // Already present
		Image: "fluent/fluent-bit:2.0",
	})

	resp := h.Handle(makeMutatingRequest(t, pod))
	patches := extractPatches(t, resp)

	sidecarCount := 0
	for _, p := range patches {
		if p.Path == "/spec/containers/-" {
			sidecarCount++
		}
	}
	assert.Equal(t, 0, sidecarCount, "Should NOT inject sidecar if already present (idempotency)")
}

func TestMutating_SkipsExemptNamespace(t *testing.T) {
	h := newMutatingHandler(t)
	pod := makeMinimalPod("test", "kube-system")
	resp := h.Handle(makeMutatingRequest(t, pod))
	assert.True(t, resp.Allowed)
	assert.Nil(t, resp.Patch, "Exempt namespace should receive no patches")
}
