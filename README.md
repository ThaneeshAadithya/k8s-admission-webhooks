# 🪝 k8s-admission-webhooks

> Production-grade Kubernetes admission webhooks in Go.
> Mutating webhook (auto-inject sidecars, enforce defaults) +
> Validating webhook (reject non-compliant pods).
> TLS via cert-manager, Prometheus metrics, full test suite.

![Go](https://img.shields.io/badge/Go-1.21-00ADD8?logo=go)
![Kubernetes](https://img.shields.io/badge/Kubernetes-1.29-326CE5?logo=kubernetes)
![cert-manager](https://img.shields.io/badge/cert--manager-TLS-00A3E0)
![License](https://img.shields.io/badge/License-MIT-green)

---

## 🏗️ Architecture

```
kubectl apply -f pod.yaml
         │
         ▼
  Kubernetes API Server
         │
         ├──► MutatingAdmissionWebhook ──► /mutate (our server)
         │         • Inject logging sidecar
         │         • Add default labels/annotations
         │         • Set imagePullPolicy: Always
         │         • Inject environment variables
         │
         ├──► ValidatingAdmissionWebhook ──► /validate (our server)
         │         • Reject: no resource limits
         │         • Reject: privileged containers
         │         • Reject: images from unapproved registries
         │         • Reject: missing required labels
         │         • Reject: root user without explicit opt-in
         │
         ▼
  Pod created (or rejected with clear error message)
```

---

## 🎯 What Each Webhook Does

### Mutating Webhook (`/mutate/pods`)
| Mutation | Condition | What It Does |
|----------|-----------|--------------|
| Sidecar injection | `sidecar.admission.io/inject: "true"` | Injects logging agent container |
| Default labels | Always | Adds `managed-by`, `webhook-version` labels |
| Image pull policy | image tag is `:latest` or missing | Sets `imagePullPolicy: Always` |
| Default resources | Container has no requests/limits | Sets sensible defaults |
| Env injection | Always | Injects `POD_NAME`, `POD_NAMESPACE` downward API env vars |

### Validating Webhook (`/validate/pods`)
| Check | Fail Condition | HTTP Response |
|-------|---------------|---------------|
| Resource limits | Any container missing CPU or memory limit | 403 |
| Privileged | Any container with `privileged: true` | 403 |
| Registry allowlist | Image not from approved registries | 403 |
| Required labels | Missing `app` or `owner` label | 403 |
| Root user | `runAsUser: 0` without annotation opt-in | 403 |
| Host namespaces | `hostPID`, `hostNetwork`, or `hostIPC: true` | 403 |

---

## 📁 Repository Structure

```
k8s-admission-webhooks/
├── cmd/webhook/         # Main entrypoint
├── pkg/
│   ├── webhooks/
│   │   ├── mutating/    # Mutating webhook handlers
│   │   ├── validating/  # Validating webhook handlers
│   │   └── handlers/    # Shared HTTP handler setup
│   ├── config/          # Configuration loading
│   └── metrics/         # Prometheus metrics
├── deploy/
│   ├── manifests/       # Kubernetes YAML manifests
│   ├── cert-manager/    # TLS certificate setup
│   └── helm/            # Helm chart
├── tests/
│   ├── unit/            # Go unit tests
│   ├── integration/     # Envtest integration tests
│   └── testdata/        # Valid/invalid pod fixtures
├── scripts/             # Build, test, deploy helpers
└── docs/                # Architecture + webhook patterns
```

---

## 🚀 Quick Start

```bash
# 1. Build and push image
make docker-build docker-push IMG=ECR_REGISTRY/k8s-admission-webhooks:latest

# 2. Install cert-manager (if not already installed)
kubectl apply -f https://github.com/cert-manager/cert-manager/releases/latest/download/cert-manager.yaml

# 3. Deploy webhook server + certificates
kubectl apply -f deploy/cert-manager/
kubectl apply -f deploy/manifests/

# 4. Verify
kubectl get pods -n webhook-system
kubectl get mutatingwebhookconfigurations
kubectl get validatingwebhookconfigurations

# 5. Test it
kubectl apply -f tests/testdata/valid/compliant-pod.yaml    # Should succeed
kubectl apply -f tests/testdata/invalid/no-limits-pod.yaml  # Should be rejected
```

## 📄 License  MIT
