package main

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
)

// File secrets are an alternative to direct environment values. Limit reads
// and suppress filesystem details so startup errors never expose credentials.
const maxSecretBytes = 8192

func readSecretFile(path, name string) (string, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s must reference a regular file", name)
	}
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("cannot open %s", name)
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s must reference a regular file", name)
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxSecretBytes+1))
	if err != nil || len(raw) > maxSecretBytes {
		return "", fmt.Errorf("cannot read %s or file is too large", name)
	}
	// Permit one conventional final line ending without altering spaces in
	// the password itself. Embedded line breaks and NULs are rejected.
	value := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if value == "" || strings.ContainsAny(value, "\r\n\x00") {
		return "", fmt.Errorf("%s must contain a nonempty single-line secret", name)
	}
	return value, nil
}

func runtimeSettings(get func(string) string) (func(string) string, error) {
	values := map[string]string{}
	for _, key := range []string{"SMTP_PASSWORD", "BOOTSTRAP_ADMIN_PASSWORD"} {
		fileKey := key + "_FILE"
		if path := get(fileKey); path != "" {
			if get(key) != "" {
				return nil, fmt.Errorf("set only one of %s and %s", key, fileKey)
			}
			value, err := readSecretFile(path, fileKey)
			if err != nil {
				return nil, err
			}
			values[key] = value
		}
	}
	if path := get("DATABASE_PASSWORD_FILE"); path != "" {
		password, err := readSecretFile(path, "DATABASE_PASSWORD_FILE")
		if err != nil {
			return nil, err
		}
		u, err := url.Parse(get("DATABASE_URL"))
		if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") ||
			u.Hostname() == "" || u.User == nil || u.User.Username() == "" {
			return nil, fmt.Errorf("DATABASE_PASSWORD_FILE requires a PostgreSQL URL with a username and host")
		}
		_, hasPassword := u.User.Password()
		query, err := url.ParseQuery(u.RawQuery)
		if err != nil || hasPassword || query.Has("password") || query.Has("user") {
			return nil, fmt.Errorf("DATABASE_PASSWORD_FILE requires a URL without password or user query overrides")
		}
		u.User = url.UserPassword(u.User.Username(), password)
		values["DATABASE_URL"] = u.String()
	}
	return func(key string) string {
		if value, ok := values[key]; ok {
			return value
		}
		return get(key)
	}, nil
}
