package main

import (
	"strings"
	"testing"
)

func TestAccountValidation(t *testing.T) {
	for _, tc := range []struct {
		input string
		ok    bool
	}{
		{" User@Example.com ", true}, {"invalid", false}, {"Name <u@example.org>", false},
		{"one@example.com\r\nBcc: other@example.com", false}, {"test @example.com", false},
	} {
		got, ok := normalizedEmail(tc.input)
		if ok != tc.ok {
			t.Errorf("%q: got %v", tc.input, ok)
		}
		if ok && got != strings.ToLower(strings.TrimSpace(tc.input)) {
			t.Errorf("not normalized: %q", got)
		}
	}
	for _, tc := range []struct {
		input string
		ok    bool
	}{
		{"short", false}, {strings.Repeat("a", 12), true}, {strings.Repeat("a", 72), true},
		{strings.Repeat("a", 73), false}, {strings.Repeat("я", 37), false}, {strings.Repeat(" ", 12), false},
	} {
		if validPassword(tc.input) != tc.ok {
			t.Errorf("password validation mismatch, length=%d", len(tc.input))
		}
	}
	if !validName("Иван Иванов") || validName("Name\nTest") || !validPhone("+7 (999) 123-45-67") || validPhone("123") || !validPhone("") || validPhone("abc1234567") {
		t.Fatal("name/phone validation mismatch")
	}
}
func TestAccountToken(t *testing.T) {
	a, err := randomToken()
	if err != nil {
		t.Fatal(err)
	}
	b, err := randomToken()
	if err != nil {
		t.Fatal(err)
	}
	if a == b || !validToken(a) || !validToken(b) || validToken("bad") || digest(a) == a || digest(a) == digest(b) {
		t.Fatal("unexpected token or digest")
	}
}
