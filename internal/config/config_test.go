package config

import (
	"encoding/base64"
	"testing"
)

func setRequiredTestEnv(t *testing.T) {
	t.Helper()
	t.Setenv("OMNIFLUX_ENV", "test")
	t.Setenv("OMNIFLUX_DATABASE_URL", "postgres://localhost/test")
	t.Setenv("OMNIFLUX_MASTER_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	t.Setenv("OMNIFLUX_API_KEY_PEPPER", "0123456789abcdef0123456789abcdef")
	t.Setenv("OMNIFLUX_BOOTSTRAP_EMAIL", "admin@example.com")
	t.Setenv("OMNIFLUX_BOOTSTRAP_PASSWORD", "password123")
}

func TestLoadTelemetryDefaults(t *testing.T) {
	setRequiredTestEnv(t)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OMNIFLUX_OTEL_CAPTURE_CONTENT", "")
	t.Setenv("OMNIFLUX_SHUTDOWN_DRAIN_SECONDS", "")

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OTELServiceName != "omniflux" {
		t.Fatalf("service name = %q", cfg.OTELServiceName)
	}
	if cfg.OTELCaptureContent {
		t.Fatal("content capture must be disabled by default")
	}
	if cfg.ShutdownDrainSeconds != 30 {
		t.Fatalf("drain seconds = %d, want 30", cfg.ShutdownDrainSeconds)
	}
}

func TestLoadShutdownDrainSeconds(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  int
	}{
		{name: "minimum", value: "1", want: 1},
		{name: "maximum", value: "600", want: 600},
		{name: "above maximum", value: "601", want: 600},
		{name: "zero", value: "0", want: 30},
		{name: "negative", value: "-10", want: 30},
		{name: "not integer", value: "1.5", want: 30},
		{name: "not numeric", value: "invalid", want: 30},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setRequiredTestEnv(t)
			t.Setenv("OMNIFLUX_SHUTDOWN_DRAIN_SECONDS", tt.value)
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.ShutdownDrainSeconds != tt.want {
				t.Fatalf("drain seconds = %d, want %d", cfg.ShutdownDrainSeconds, tt.want)
			}
		})
	}
}

func TestLoadTelemetryOverrides(t *testing.T) {
	setRequiredTestEnv(t)
	t.Setenv("OTEL_SERVICE_NAME", "gateway-test")
	t.Setenv("OMNIFLUX_OTEL_CAPTURE_CONTENT", "true")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OTELServiceName != "gateway-test" || !cfg.OTELCaptureContent {
		t.Fatalf("unexpected telemetry config: %+v", cfg)
	}
}
