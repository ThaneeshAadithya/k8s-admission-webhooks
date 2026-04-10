// main.go — Kubernetes Admission Webhook Server
// Runs both mutating and validating webhooks on a single TLS server.
// Metrics exposed at :8080/metrics, health at :8080/healthz
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/YOUR_ORG/k8s-admission-webhooks/pkg/config"
	"github.com/YOUR_ORG/k8s-admission-webhooks/pkg/metrics"
	"github.com/YOUR_ORG/k8s-admission-webhooks/pkg/webhooks/handlers"
	"github.com/YOUR_ORG/k8s-admission-webhooks/pkg/webhooks/mutating"
	"github.com/YOUR_ORG/k8s-admission-webhooks/pkg/webhooks/validating"
)

func main() {
	var (
		webhookPort    = flag.Int("webhook-port", 8443, "Port for the webhook HTTPS server")
		metricsPort    = flag.Int("metrics-port", 8080, "Port for metrics and health endpoints")
		tlsCertFile    = flag.String("tls-cert-file", "/etc/webhook/certs/tls.crt", "TLS certificate file")
		tlsKeyFile     = flag.String("tls-key-file", "/etc/webhook/certs/tls.key", "TLS key file")
		logLevel       = flag.String("log-level", "info", "Log level: debug, info, warn, error")
		configFile     = flag.String("config", "/etc/webhook/config/config.yaml", "Config file path")
	)
	flag.Parse()

	// ── Logger ──────────────────────────────────────────────────────────────
	logger := buildLogger(*logLevel)
	defer logger.Sync() //nolint:errcheck

	logger.Info("Starting admission webhook server",
		zap.Int("webhookPort", *webhookPort),
		zap.Int("metricsPort", *metricsPort),
	)

	// ── Config ───────────────────────────────────────────────────────────────
	cfg, err := config.Load(*configFile)
	if err != nil {
		logger.Fatal("Failed to load config", zap.Error(err))
	}
	logger.Info("Config loaded",
		zap.Strings("allowedRegistries", cfg.AllowedRegistries),
		zap.Bool("sidecarInjectionEnabled", cfg.SidecarInjection.Enabled),
	)

	// ── Metrics ───────────────────────────────────────────────────────────────
	m := metrics.New()

	// ── Webhook handlers ──────────────────────────────────────────────────────
	mutatingHandler  := mutating.NewHandler(cfg, logger, m)
	validatingHandler := validating.NewHandler(cfg, logger, m)

	// ── Webhook mux (HTTPS on webhookPort) ──────────────────────────────────
	webhookMux := http.NewServeMux()
	webhookMux.HandleFunc("/mutate/pods",   handlers.AdmissionHandler(mutatingHandler, logger))
	webhookMux.HandleFunc("/validate/pods", handlers.AdmissionHandler(validatingHandler, logger))
	webhookMux.HandleFunc("/healthz",       handlers.HealthHandler)
	webhookMux.HandleFunc("/readyz",        handlers.ReadyHandler)

	// ── Metrics mux (HTTP on metricsPort) ────────────────────────────────────
	metricsMux := http.NewServeMux()
	metricsMux.Handle("/metrics", m.Handler())
	metricsMux.HandleFunc("/healthz", handlers.HealthHandler)

	// ── TLS config ───────────────────────────────────────────────────────────
	tlsCert, err := tls.LoadX509KeyPair(*tlsCertFile, *tlsKeyFile)
	if err != nil {
		logger.Fatal("Failed to load TLS certificate", zap.Error(err),
			zap.String("cert", *tlsCertFile),
			zap.String("key", *tlsKeyFile),
		)
	}

	webhookServer := &http.Server{
		Addr:    fmt.Sprintf(":%d", *webhookPort),
		Handler: webhookMux,
		TLSConfig: &tls.Config{
			Certificates: []tls.Certificate{tlsCert},
			MinVersion:   tls.VersionTLS13,
			// Strong cipher suites only
			CipherSuites: []uint16{
				tls.TLS_AES_128_GCM_SHA256,
				tls.TLS_AES_256_GCM_SHA384,
				tls.TLS_CHACHA20_POLY1305_SHA256,
			},
		},
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		MaxHeaderBytes:    1 << 20,  // 1 MB
	}

	metricsServer := &http.Server{
		Addr:              fmt.Sprintf(":%d", *metricsPort),
		Handler:           metricsMux,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
	}

	// ── Start servers ─────────────────────────────────────────────────────────
	errCh := make(chan error, 2)

	go func() {
		logger.Info("Webhook server starting", zap.String("addr", webhookServer.Addr))
		if err := webhookServer.ListenAndServeTLS("", ""); err != nil && err != http.ErrServerClosed {
			errCh <- fmt.Errorf("webhook server error: %w", err)
		}
	}()

	go func() {
		logger.Info("Metrics server starting", zap.String("addr", metricsServer.Addr))
		if err := metricsServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- fmt.Errorf("metrics server error: %w", err)
		}
	}()

	// ── Graceful shutdown ─────────────────────────────────────────────────────
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)

	select {
	case sig := <-sigCh:
		logger.Info("Received shutdown signal", zap.String("signal", sig.String()))
	case err := <-errCh:
		logger.Error("Server error", zap.Error(err))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := webhookServer.Shutdown(ctx); err != nil {
		logger.Error("Webhook server shutdown error", zap.Error(err))
	}
	if err := metricsServer.Shutdown(ctx); err != nil {
		logger.Error("Metrics server shutdown error", zap.Error(err))
	}

	logger.Info("Webhook server stopped")
}

func buildLogger(level string) *zap.Logger {
	var zapLevel zapcore.Level
	switch level {
	case "debug":
		zapLevel = zapcore.DebugLevel
	case "warn":
		zapLevel = zapcore.WarnLevel
	case "error":
		zapLevel = zapcore.ErrorLevel
	default:
		zapLevel = zapcore.InfoLevel
	}

	cfg := zap.NewProductionConfig()
	cfg.Level = zap.NewAtomicLevelAt(zapLevel)
	cfg.OutputPaths = []string{"stdout"}
	cfg.EncoderConfig.TimeKey = "ts"
	cfg.EncoderConfig.EncodeTime = zapcore.ISO8601TimeEncoder

	logger, err := cfg.Build(zap.AddCallerSkip(0))
	if err != nil {
		panic(fmt.Sprintf("failed to build logger: %v", err))
	}
	return logger
}
