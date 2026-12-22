package main

import (
	"testing"
	"time"
)

func TestOrderFingerprintNormalizesRequest(t *testing.T) {
	price := int64(42000)
	start := time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC)
	a := createOrderRequest{RequestKey: "test-request-0001", ServiceID: 1, QuoteRevision: "q", QuotePrice: &price, Address: "  Адрес  ", Description: "Задача ", WindowStart: start, WindowEnd: start.Add(time.Hour), Duration: 30}
	b := a
	b.Address = "Адрес"
	b.Description = "Задача"
	b.RequestKey = "test-request-0002"
	b.WindowStart = start.In(time.FixedZone("MSK", 3*3600))
	hash, err := orderFingerprint(a)
	if err != nil {
		t.Fatal(err)
	}
	second, err := orderFingerprint(b)
	if err != nil || second != hash {
		t.Fatalf("same payload differs: %v", err)
	}
	b.Duration = 45
	third, err := orderFingerprint(b)
	if err != nil || third == hash {
		t.Fatal("changed duration should change fingerprint")
	}
}

func TestRequestKeys(t *testing.T) {
	for _, key := range []string{"", "short", "invalid key 123456789", "юникод-123456789012345", "123456789012345!"} {
		if validRequestKey(key) {
			t.Fatalf("accepted invalid key %q", key)
		}
	}
	if !validRequestKey("0123456789abcdef-ABC") {
		t.Fatal("rejected valid key")
	}
}

func TestChatStateAndCursor(t *testing.T) {
	for _, status := range []string{"created", "offered", "completed", "cancelled", "unknown"} {
		if (chatThread{Status: status}).writable() {
			t.Fatalf("unexpected writable state %s", status)
		}
	}
	for _, status := range []string{"accepted", "on_the_way", "arrived", "in_progress", "awaiting_confirmation"} {
		if !(chatThread{Status: status}).writable() {
			t.Fatalf("unexpected closed state %s", status)
		}
	}
	for _, pair := range [][2]string{{"-1", ""}, {"", "0"}, {"1", "2"}, {"bad", ""}, {"", "9223372036854775808"}} {
		if _, err := parseChatCursor(pair[0], pair[1]); err == nil {
			t.Fatalf("invalid cursor accepted %v", pair)
		}
	}
	cursor, err := parseChatCursor("10", "")
	if err != nil || cursor.after != 10 || cursor.before != 0 {
		t.Fatal("incorrect cursor")
	}
}
