# How Kubernetes Admission Webhooks Work

## The Admission Chain

When `kubectl apply` is run:
```
kubectl → API Server → Authentication → Authorization → Admission Control → etcd
                                                              ↓
                                                    MutatingAdmissionWebhook
                                                    ValidatingAdmissionWebhook
```

## Request Flow

1. API server receives the request
2. Serialises the object into an `AdmissionReview` JSON
3. Sends HTTPS POST to each webhook server in order
4. Webhook returns `AdmissionResponse` with `allowed: true/false`
5. For mutating webhooks: also returns JSON patches
6. If any webhook returns `allowed: false`: request is rejected
7. If all allowed: object is written to etcd

## TLS Requirement

Webhooks MUST be served over HTTPS. The API server:
- Validates the server's TLS certificate against the `caBundle` in the WebhookConfiguration
- We use cert-manager to auto-provision and rotate this cert
- cert-manager injects the CA bundle via the `cert-manager.io/inject-ca-from` annotation

## Failure Policies

```yaml
failurePolicy: Ignore  # If webhook is unavailable, allow the request
failurePolicy: Fail    # If webhook is unavailable, BLOCK the request
```

- Mutating webhook: `Ignore` — a missed mutation is recoverable
- Validating webhook: `Fail` — a missed validation could allow bad pods

## Infinite Loop Prevention

The webhook server's own namespace (`webhook-system`) is excluded via
`namespaceSelector` — otherwise the API server would call our webhook
to validate our own pods, and if the webhook is down, nothing can start.

## JSON Patches (RFC 6902)

Mutating webhooks return patches:
```json
[
  {"op": "add", "path": "/metadata/labels/managed-by", "value": "webhook"},
  {"op": "replace", "path": "/spec/containers/0/imagePullPolicy", "value": "Always"}
]
```

Operations: `add`, `remove`, `replace`, `move`, `copy`, `test`
