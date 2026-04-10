#!/usr/bin/env bash
# deploy.sh — Deploy or update the admission webhook server
set -euo pipefail

IMAGE_TAG="${1:?Usage: $0 <image-tag>}"
NAMESPACE="webhook-system"
ECR_REGISTRY="${ECR_REGISTRY:?ECR_REGISTRY env var required}"

log() { echo "[$(date -u '+%H:%M:%S')] $*"; }

log "==> Deploying k8s-admission-webhooks"
log "    Image tag: ${IMAGE_TAG}"

# Install cert-manager if not present
if ! kubectl get namespace cert-manager &>/dev/null; then
  log "Installing cert-manager..."
  kubectl apply -f \
    https://github.com/cert-manager/cert-manager/releases/latest/download/cert-manager.yaml
  kubectl wait --for=condition=ready pod \
    -l app=cert-manager -n cert-manager --timeout=120s
fi

# Apply TLS certificate
log "Applying TLS certificate..."
kubectl apply -f deploy/cert-manager/certificate.yaml

# Apply webhook manifests
log "Applying webhook deployment..."
sed "s|ECR_REGISTRY|${ECR_REGISTRY}|g; s|IMAGE_TAG|${IMAGE_TAG}|g" \
  deploy/manifests/webhook-deployment.yaml | kubectl apply -f -

# Apply webhook configurations (cert-manager injects CA bundle)
kubectl apply -f deploy/manifests/webhook-configuration.yaml

# Wait for rollout
log "Waiting for rollout..."
kubectl rollout status deployment/k8s-admission-webhooks \
  -n "${NAMESPACE}" --timeout=120s

log ""
log "✅ Webhook deployed!"
log "   Test: kubectl apply -f tests/testdata/valid/compliant-pod.yaml"
log "   Test: kubectl apply -f tests/testdata/invalid/no-limits-pod.yaml"
