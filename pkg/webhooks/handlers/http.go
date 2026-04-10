// Package handlers provides shared HTTP handler wiring for admission webhooks.
package handlers

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"go.uber.org/zap"
	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
)

var (
	runtimeScheme = runtime.NewScheme()
	codecs        = serializer.NewCodecFactory(runtimeScheme)
)

// WebhookHandler is the interface both mutating and validating handlers implement.
type WebhookHandler interface {
	Handle(req *admissionv1.AdmissionRequest) *admissionv1.AdmissionResponse
}

// AdmissionHandler wraps a WebhookHandler as an http.HandlerFunc.
// It handles request parsing, response serialisation, error handling, and logging.
func AdmissionHandler(handler WebhookHandler, logger *zap.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		// Only accept POST
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}

		// Must be JSON
		if r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
			return
		}

		// Read body (limit to 10 MB)
		body, err := io.ReadAll(io.LimitReader(r.Body, 10<<20))
		if err != nil {
			logger.Error("Failed to read request body", zap.Error(err))
			http.Error(w, "Failed to read body", http.StatusBadRequest)
			return
		}
		defer r.Body.Close()

		// Decode AdmissionReview
		var admissionReview admissionv1.AdmissionReview
		if err := json.Unmarshal(body, &admissionReview); err != nil {
			logger.Error("Failed to decode AdmissionReview", zap.Error(err))
			http.Error(w, fmt.Sprintf("failed to decode AdmissionReview: %v", err), http.StatusBadRequest)
			return
		}

		if admissionReview.Request == nil {
			http.Error(w, "AdmissionReview.Request is nil", http.StatusBadRequest)
			return
		}

		// Invoke handler
		response := handler.Handle(admissionReview.Request)

		// Build response
		admissionReview.Response = response
		admissionReview.Response.UID = admissionReview.Request.UID

		responseBytes, err := json.Marshal(admissionReview)
		if err != nil {
			logger.Error("Failed to marshal response", zap.Error(err))
			http.Error(w, "Failed to marshal response", http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write(responseBytes); err != nil {
			logger.Error("Failed to write response", zap.Error(err))
		}

		logger.Debug("Webhook request handled",
			zap.String("path", r.URL.Path),
			zap.Bool("allowed", response.Allowed),
			zap.Duration("latency", time.Since(start)),
		)
	}
}

// HealthHandler returns 200 OK — used by liveness probe.
func HealthHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, `{"status":"ok","timestamp":"%s"}`, time.Now().UTC().Format(time.RFC3339))
}

// ReadyHandler returns 200 OK — used by readiness probe.
func ReadyHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, `{"ready":true}`)
}

func errAdmissionResponse(msg string) *admissionv1.AdmissionResponse {
	return &admissionv1.AdmissionResponse{
		Allowed: false,
		Result:  &metav1.Status{Code: 500, Message: msg},
	}
}
