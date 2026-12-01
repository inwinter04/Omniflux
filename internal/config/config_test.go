package config

import (
	"context"
	"encoding/base64"
	"net/netip"
	"slices"
	"strings"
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

	cfg, err := Load(context.Background())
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
			cfg, err := Load(context.Background())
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
	cfg, err := Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OTELServiceName != "gateway-test" || !cfg.OTELCaptureContent {
		t.Fatalf("unexpected telemetry config: %+v", cfg)
	}
}

func TestLoadStaticMasterKey(t *testing.T) {
	setRequiredTestEnv(t)
	t.Setenv("OMNIFLUX_MASTER_KEY_PROVIDER", "static")
	want := []byte("0123456789abcdef0123456789abcdef")
	t.Setenv("OMNIFLUX_MASTER_KEY", base64.StdEncoding.EncodeToString(want))
	cfg, err := Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.MasterKey, want) {
		t.Fatalf("master key = %v, want static key", cfg.MasterKey)
	}
}

func TestLoadTrustedProxies(t *testing.T) {
	tests := []struct {
		name      string
		value     string
		want      []netip.Prefix
		wantError string
	}{
		{name: "unset is legacy", value: "", want: nil},
		{name: "whitespace is legacy", value: " ", want: nil},
		{
			name:  "mixed addresses and CIDRs",
			value: "10.0.0.8, 192.168.0.0/24,2001:db8::1",
			want: []netip.Prefix{
				netip.PrefixFrom(netip.MustParseAddr("10.0.0.8"), 32),
				netip.MustParsePrefix("192.168.0.0/24").Masked(),
				netip.PrefixFrom(netip.MustParseAddr("2001:db8::1"), 128),
			},
		},
		{
			name:  "unmasked CIDR is normalized",
			value: "192.168.1.9/24",
			want:  []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")},
		},
		{
			name:  "IPv4-mapped address is normalized to IPv4",
			value: "::ffff:10.0.0.8",
			want:  []netip.Prefix{netip.PrefixFrom(netip.MustParseAddr("10.0.0.8"), 32)},
		},
		{name: "invalid address", value: "10.0.0.256", wantError: `invalid OMNIFLUX_TRUSTED_PROXIES item "10.0.0.256"`},
		{name: "invalid CIDR", value: "10.0.0.0/33", wantError: `invalid OMNIFLUX_TRUSTED_PROXIES item "10.0.0.0/33"`},
		{name: "empty item", value: "10.0.0.8,,192.168.0.1", wantError: "empty item"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setRequiredTestEnv(t)
			t.Setenv("OMNIFLUX_TRUSTED_PROXIES", tt.value)
			cfg, err := Load(context.Background())
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("error = %v, want contains %q", err, tt.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(cfg.TrustedProxies, tt.want) {
				t.Fatalf("trusted proxies = %v, want %v", cfg.TrustedProxies, tt.want)
			}
		})
	}
}
