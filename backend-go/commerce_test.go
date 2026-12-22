package main

import "testing"

func TestPriceQuote(t *testing.T) {
	service := catalogService{ID: 1, Name: "test", Skill: "general", Base: 30000, Hourly: 90000, Active: true, Revision: 2}
	cfg := commissionSettings{BasisPoints: 1500, Revision: 3}
	for _, tc := range []struct {
		minutes    int
		price, fee int64
	}{
		{15, 52500, 7875}, {30, 75000, 11250}, {60, 120000, 18000}, {480, 750000, 112500},
	} {
		got, err := calculateQuote(service, cfg, tc.minutes)
		if err != nil || got.Price != tc.price || got.Commission != tc.fee || got.Net != tc.price-tc.fee || got.Revision != "2:3" {
			t.Fatalf("minutes %d: %+v %v", tc.minutes, got, err)
		}
	}
	if _, err := calculateQuote(service, cfg, 14); err == nil {
		t.Fatal("invalid duration accepted")
	}
	service.Active = false
	if _, err := calculateQuote(service, cfg, 60); err == nil {
		t.Fatal("inactive service accepted")
	}
}
func TestPriceRounding(t *testing.T) {
	s := catalogService{ID: 1, Name: "tiny", Skill: "general", Hourly: 1, Active: true}
	q, err := calculateQuote(s, commissionSettings{BasisPoints: 5000}, 15)
	if err != nil || q.Price != 1 || q.Commission != 1 || q.Net != 0 {
		t.Fatalf("unexpected minimum price: %+v %v", q, err)
	}
}
