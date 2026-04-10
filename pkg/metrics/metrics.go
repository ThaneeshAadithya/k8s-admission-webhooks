// Package metrics provides Prometheus metrics for the webhook server.
package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics holds all Prometheus counters and histograms for the webhook server.
type Metrics struct {
	// MutationsTotal counts mutations by result and namespace.
	MutationsTotal *prometheus.CounterVec

	// ValidationDenials counts validation rejections by reason and namespace.
	ValidationDenials *prometheus.CounterVec

	// ValidationAllowances counts successful validations by namespace.
	ValidationAllowances *prometheus.CounterVec

	// SidecarInjections counts sidecar injections by namespace.
	SidecarInjections *prometheus.CounterVec

	// WebhookLatency measures webhook handler latency in seconds.
	WebhookLatency *prometheus.HistogramVec

	registry *prometheus.Registry
}

// New creates and registers all Prometheus metrics.
func New() *Metrics {
	registry := prometheus.NewRegistry()
	factory  := promauto.With(registry)

	m := &Metrics{registry: registry}

	m.MutationsTotal = factory.NewCounterVec(prometheus.CounterOpts{
		Namespace: "webhook",
		Subsystem: "mutating",
		Name:      "mutations_total",
		Help:      "Total number of pod mutations by result and namespace.",
	}, []string{"result", "namespace"})

	m.ValidationDenials = factory.NewCounterVec(prometheus.CounterOpts{
		Namespace: "webhook",
		Subsystem: "validating",
		Name:      "denials_total",
		Help:      "Total number of pod validation denials by reason and namespace.",
	}, []string{"reason", "namespace"})

	m.ValidationAllowances = factory.NewCounterVec(prometheus.CounterOpts{
		Namespace: "webhook",
		Subsystem: "validating",
		Name:      "allowances_total",
		Help:      "Total number of pod validations allowed by namespace.",
	}, []string{"namespace"})

	m.SidecarInjections = factory.NewCounterVec(prometheus.CounterOpts{
		Namespace: "webhook",
		Subsystem: "mutating",
		Name:      "sidecar_injections_total",
		Help:      "Total number of sidecar injections by namespace.",
	}, []string{"namespace"})

	m.WebhookLatency = factory.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "webhook",
		Name:      "request_duration_seconds",
		Help:      "Webhook handler latency in seconds.",
		Buckets:   prometheus.DefBuckets,
	}, []string{"webhook", "result"})

	return m
}

// Handler returns the Prometheus HTTP handler for the /metrics endpoint.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{
		EnableOpenMetrics: true,
	})
}
