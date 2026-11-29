package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"github.com/inwinter04/omniflux/internal/auth"
)

type Config struct {
	Env                  string
	HTTPAddr             string
	DatabaseURL          string
	RedisAddr            string
	BootstrapEmail       string
	BootstrapPassword    string
	MasterKey            []byte
	APIKeyPepper         string
	OTLTEndpoint         string
	OTELServiceName      string
	OTELCaptureContent   bool
	ShutdownDrainSeconds int
	RateLimitPerMin      int
	BudgetFailOpen       bool
	TrustedProxies       []netip.Prefix
}

func Load() (Config, error) {
	c := Config{
		Env:                  getenv("OMNIFLUX_ENV", "development"),
		HTTPAddr:             getenv("OMNIFLUX_HTTP_ADDR", "127.0.0.1:8080"),
		DatabaseURL:          os.Getenv("OMNIFLUX_DATABASE_URL"),
		RedisAddr:            getenv("OMNIFLUX_REDIS_ADDR", "localhost:6379"),
		BootstrapEmail:       strings.ToLower(strings.TrimSpace(os.Getenv("OMNIFLUX_BOOTSTRAP_EMAIL"))),
		BootstrapPassword:    os.Getenv("OMNIFLUX_BOOTSTRAP_PASSWORD"),
		APIKeyPepper:         os.Getenv("OMNIFLUX_API_KEY_PEPPER"),
		OTLTEndpoint:         os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"),
		OTELServiceName:      getenv("OTEL_SERVICE_NAME", "omniflux"),
		OTELCaptureContent:   getenvBool("OMNIFLUX_OTEL_CAPTURE_CONTENT", false),
		ShutdownDrainSeconds: getenvDrainSeconds("OMNIFLUX_SHUTDOWN_DRAIN_SECONDS", 30),
		RateLimitPerMin:      getenvInt("OMNIFLUX_RATE_LIMIT_PER_MIN", 60),
		BudgetFailOpen:       getenvBool("OMNIFLUX_BUDGET_FAIL_OPEN", false),
		TrustedProxies:       nil,
	}
	masterKey, err := base64.StdEncoding.DecodeString(os.Getenv("OMNIFLUX_MASTER_KEY"))
	if err != nil {
		return c, fmt.Errorf("decode OMNIFLUX_MASTER_KEY: %w", err)
	}
	if len(masterKey) != 32 {
		return c, errors.New("OMNIFLUX_MASTER_KEY must decode to exactly 32 bytes")
	}
	c.MasterKey = masterKey
	if c.DatabaseURL == "" {
		return c, errors.New("OMNIFLUX_DATABASE_URL is required")
	}
	if len(c.APIKeyPepper) < 32 {
		return c, errors.New("OMNIFLUX_API_KEY_PEPPER must be at least 32 characters")
	}
	if c.BootstrapEmail == "" || !strings.Contains(c.BootstrapEmail, "@") {
		return c, errors.New("OMNIFLUX_BOOTSTRAP_EMAIL is invalid")
	}
	trustedProxies, err := parseTrustedProxies(os.Getenv("OMNIFLUX_TRUSTED_PROXIES"))
	if err != nil {
		return c, err
	}
	c.TrustedProxies = trustedProxies
	if err := auth.ValidatePassword(c.BootstrapPassword); err != nil {
		return c, errors.New("OMNIFLUX_BOOTSTRAP_PASSWORD must be 8-128 characters and include both letters and numbers")
	}
	return c, nil
}

// parseTrustedProxies 解析安全边界配置；任何非空配置项非法都直接拒绝启动。
func parseTrustedProxies(value string) ([]netip.Prefix, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	items := strings.Split(value, ",")
	prefixes := make([]netip.Prefix, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			return nil, fmt.Errorf("OMNIFLUX_TRUSTED_PROXIES contains an empty item")
		}
		var prefix netip.Prefix
		var err error
		if strings.Contains(item, "/") {
			prefix, err = netip.ParsePrefix(item)
			if err == nil {
				prefix = prefix.Masked()
			}
		} else {
			var addr netip.Addr
			addr, err = netip.ParseAddr(item)
			if err == nil {
				// IPv4 映射地址按普通 IPv4 处理,与解析对端地址时的还原保持一致。
				addr = addr.Unmap()
				prefix = netip.PrefixFrom(addr, addr.BitLen())
			}
		}
		if err != nil {
			return nil, fmt.Errorf("invalid OMNIFLUX_TRUSTED_PROXIES item %q: %w", item, err)
		}
		prefixes = append(prefixes, prefix)
	}
	return prefixes, nil
}

func getenv(key, fallback string) string {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	return v
}

func getenvInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func getenvDrainSeconds(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return fallback
	}
	return min(n, 600)
}

func getenvBool(key string, fallback bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	value, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return value
}
