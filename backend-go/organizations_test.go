package main

import (
	"strings"
	"testing"
)

func TestOrganizationName(t *testing.T) {
	for _, name := range []string{"", "   ", "a\nb", strings.Repeat("я", 121)} {
		if _, err := orgName(name); err == nil {
			t.Errorf("accepted invalid name %q", name)
		}
	}
	for _, name := range []string{"Строй Сервис", strings.Repeat("я", 120), " A "} {
		if got, err := orgName(name); err != nil || got != strings.TrimSpace(name) {
			t.Errorf("name=%q, got=%q, err=%v", name, got, err)
		}
	}
}
func TestOrganizationRoles(t *testing.T) {
	for _, role := range []string{"owner", "admin", "unknown", ""} {
		if orgMemberRole(role, "company") || orgMemberRole(role, "independent_team") {
			t.Errorf("accepted prohibited role %q", role)
		}
	}
	for _, role := range []string{"manager", "dispatcher", "accountant", "master"} {
		if !orgMemberRole(role, "company") {
			t.Errorf("company role rejected: %s", role)
		}
		if orgMemberRole(role, "independent_team") != (role == "master") {
			t.Errorf("independent role rule failed: %s", role)
		}
	}
}
