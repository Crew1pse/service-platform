package main

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

type runtimeConfig struct {
	mode, demoPassword, adminEmail, adminPassword string
	trustedProxies                                []string
	databaseURL                                   string
	mailer                                        localMailer
}

func loadRuntimeConfig() (runtimeConfig, error) {
	settings, err := runtimeSettings(os.Getenv)
	if err != nil {
		return runtimeConfig{}, err
	}
	return readRuntimeConfig(settings)
}

// Separate local demonstrations from deployments with non-demo accounts.
// Validation runs before any database or network side effects.
func readRuntimeConfig(get func(string) string) (runtimeConfig, error) {
	if !validQueueRegion(get("MATCH_QUEUE_REGION")) {
		return runtimeConfig{}, fmt.Errorf("MATCH_QUEUE_REGION must be an empty string or a 3-character geohash")
	}
	cfg := runtimeConfig{
		mode: get("PLATFORM_MODE"), demoPassword: get("DEMO_PASSWORD"), databaseURL: get("DATABASE_URL"),
		adminEmail: get("BOOTSTRAP_ADMIN_EMAIL"), adminPassword: get("BOOTSTRAP_ADMIN_PASSWORD"),
		mailer: localMailer{
			addr: get("SMTP_ADDR"), origin: get("PUBLIC_BASE_URL"),
			sender: get("SMTP_FROM"), username: get("SMTP_USERNAME"),
			password: get("SMTP_PASSWORD"), requireTLS: get("SMTP_STARTTLS") == "true",
		},
	}
	if cfg.mode == "" {
		cfg.mode = "demo" // Compatibility with local development scripts.
	}
	switch cfg.mode {
	case "demo", "private":
	default:
		return cfg, fmt.Errorf("PLATFORM_MODE must be demo or private")
	}
	for _, raw := range strings.Split(get("TRUSTED_PROXIES"), ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		ip := net.ParseIP(raw)
		if ip == nil || ip.IsUnspecified() || ip.IsMulticast() {
			return cfg, fmt.Errorf("TRUSTED_PROXIES must contain explicit proxy IP addresses")
		}
		cfg.trustedProxies = append(cfg.trustedProxies, ip.String())
	}
	if cfg.demoPassword != "" && !validPassword(cfg.demoPassword) {
		return cfg, fmt.Errorf("DEMO_PASSWORD must contain 12–72 bytes")
	}
	if cfg.mode == "demo" {
		if cfg.adminEmail != "" || cfg.adminPassword != "" {
			return cfg, fmt.Errorf("administrator bootstrap is available only in private mode")
		}
		return cfg, nil
	}
	if cfg.demoPassword != "" {
		return cfg, fmt.Errorf("DEMO_PASSWORD must not be set in private mode")
	}
	origin, err := url.Parse(cfg.mailer.origin)
	if err != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil ||
		origin.RawQuery != "" || origin.Fragment != "" || (origin.Path != "" && origin.Path != "/") {
		return cfg, fmt.Errorf("private mode requires an HTTPS PUBLIC_BASE_URL origin")
	}
	if get("SECURE_COOKIE") != "true" {
		return cfg, fmt.Errorf("private mode requires SECURE_COOKIE=true")
	}
	dbConfig, err := pgxpool.ParseConfig(cfg.databaseURL)
	if err != nil || cfg.databaseURL == "" || len(dbConfig.ConnConfig.Password) < 16 || dbConfig.ConnConfig.Password == "localdev" {
		return cfg, fmt.Errorf("private mode requires an explicit database URL with a non-default password of at least 16 bytes")
	}
	if _, _, err := net.SplitHostPort(cfg.mailer.addr); err != nil || !cfg.mailer.requireTLS ||
		cfg.mailer.username == "" || cfg.mailer.password == "" {
		return cfg, fmt.Errorf("private mode requires authenticated SMTP with SMTP_STARTTLS=true")
	}
	if email, ok := normalizedEmail(cfg.mailer.sender); !ok || email != cfg.mailer.sender || strings.HasSuffix(email, "@platform.demo") {
		return cfg, fmt.Errorf("private mode requires a valid SMTP_FROM")
	}
	if cfg.adminEmail != "" || cfg.adminPassword != "" {
		email, ok := normalizedEmail(cfg.adminEmail)
		if !ok || strings.HasSuffix(email, "@demo.local") || !validPassword(cfg.adminPassword) {
			return cfg, fmt.Errorf("invalid administrator bootstrap credentials")
		}
		cfg.adminEmail = email
	}
	return cfg, nil
}
