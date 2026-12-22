package main

import (
	"encoding/hex"
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"
)

func normalizedEmail(raw string) (string, bool) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if len(value) < 3 || len(value) > 254 || strings.ContainsAny(value, "\r\n") {
		return "", false
	}
	for _, r := range value {
		if r > 127 || unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", false
		}
	}
	parsed, err := mail.ParseAddress(value)
	return value, err == nil && parsed.Address == value && parsed.Name == "" && strings.Contains(value, "@")
}

func validName(raw string) bool {
	count := utf8.RuneCountInString(raw)
	if count < 2 || count > 100 {
		return false
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// bcrypt's limit is in bytes, not Unicode characters.
func validPassword(raw string) bool {
	return len(raw) >= 12 && len(raw) <= 72 && utf8.ValidString(raw) && strings.TrimSpace(raw) != ""
}

func validToken(raw string) bool {
	if len(raw) != 64 {
		return false
	}
	_, err := hex.DecodeString(raw)
	return err == nil
}

func validPhone(raw string) bool {
	if raw == "" {
		return true
	}
	if len(raw) > 24 {
		return false
	}
	digits := 0
	for i, r := range raw {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == '+' && i == 0:
		case strings.ContainsRune(" ()-", r):
		default:
			return false
		}
	}
	return digits >= 7 && digits <= 15
}
