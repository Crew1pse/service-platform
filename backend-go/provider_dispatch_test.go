package main

import (
	"encoding/json"
	"testing"
)

func TestProviderPreference(t *testing.T) {
	for _, preference := range []string{"solo", "team", "company", "any"} {
		if !validProviderPreference(preference) {
			t.Fatal(preference)
		}
		for _, kind := range []string{"solo", "team", "company"} {
			if allowsProvider(preference, kind) != (preference == "any" || preference == kind) {
				t.Fatalf("%s / %s", preference, kind)
			}
		}
	}
	if validProviderPreference("") || allowsProvider("any", "unknown") || allowsProvider("any", "any") {
		t.Fatal("invalid kinds allowed")
	}
}
func TestProviderIdentityOnPlan(t *testing.T) {
	a := assignment{OrderID: 3, ExecutorID: 5, providerChoice: providerChoice{ID: 7, Kind: "company", Name: "Service"}}
	raw, e := json.Marshal(a)
	if e != nil {
		t.Fatal(e)
	}
	var restored assignment
	if e = json.Unmarshal(raw, &restored); e != nil || restored.ID != 7 || restored.ExecutorID != 5 || restored.Kind != "company" {
		t.Fatalf("invalid round trip: %+v %v", restored, e)
	}
}
func TestLegacyOrderFingerprint(t *testing.T) {
	req := createOrderRequest{Address: "test", Duration: 30}
	original, e := orderFingerprint(req)
	if e != nil {
		t.Fatal(e)
	}
	req.ProviderPreference = "solo"
	solo, e := orderFingerprint(req)
	if e != nil || solo != original {
		t.Fatal("V20 request identity changed")
	}
	req.ProviderPreference = "team"
	team, e := orderFingerprint(req)
	if e != nil || team == solo {
		t.Fatal("provider preference must affect request identity")
	}
}
