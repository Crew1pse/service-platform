package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRuntimeFileSecrets(t *testing.T) {
	dir := t.TempDir()
	write := func(name, value string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	password := "Secret:/?#@%!0123456789"
	base := map[string]string{
		"PLATFORM_MODE": "private", "PUBLIC_BASE_URL": "https://stage.example.test",
		"SECURE_COOKIE": "true", "DATABASE_URL": "postgres://platform_app@db:5432/platform?sslmode=disable",
		"DATABASE_PASSWORD_FILE": write("database", password+"\r\n"),
		"SMTP_ADDR":              "smtp.example.test:587", "SMTP_FROM": "accounts@example.test",
		"SMTP_STARTTLS": "true", "SMTP_USERNAME": "service",
		"SMTP_PASSWORD_FILE":            write("smtp", "smtp password!\n"),
		"BOOTSTRAP_ADMIN_EMAIL":         "admin@example.test",
		"BOOTSTRAP_ADMIN_PASSWORD_FILE": write("admin", "ExampleAdminPassword123!"),
	}
	settings, err := runtimeSettings(func(k string) string { return base[k] })
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := readRuntimeConfig(settings)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.ParseConfig(cfg.databaseURL)
	if err != nil || pool.ConnConfig.Password != password ||
		pool.ConnConfig.User != "platform_app" || cfg.mailer.password != "smtp password!" ||
		cfg.adminPassword != "ExampleAdminPassword123!" {
		t.Fatal("resolved file credentials were not used")
	}
	cases := []struct{ label, key, value string }{
		{"duplicate SMTP", "SMTP_PASSWORD", "duplicate"},
		{"duplicate bootstrap", "BOOTSTRAP_ADMIN_PASSWORD", "duplicate"},
		{"duplicate database", "DATABASE_URL", "postgres://platform_app:duplicate@db/platform"},
		{"query password", "DATABASE_URL", "postgres://platform_app@db/platform?password=duplicate"},
		{"query user", "DATABASE_URL", "postgres://platform_app@db/platform?user=postgres"},
		{"invalid connection string", "DATABASE_URL", "host=db user=platform_app"},
		{"missing file", "SMTP_PASSWORD_FILE", filepath.Join(dir, "absent")},
		{"directory", "SMTP_PASSWORD_FILE", dir},
		{"oversize", "SMTP_PASSWORD_FILE", write("large", strings.Repeat("x", maxSecretBytes+1))},
		{"multiline", "SMTP_PASSWORD_FILE", write("lines", "first\nsecond")},
		{"empty", "DATABASE_PASSWORD_FILE", write("empty", "\n")},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			_, err := runtimeSettings(func(k string) string {
				if k == tc.key {
					return tc.value
				}
				return base[k]
			})
			if err == nil || strings.Contains(err.Error(), password) {
				t.Fatalf("unsafe configuration was accepted or error exposed credential")
			}
		})
	}
}
