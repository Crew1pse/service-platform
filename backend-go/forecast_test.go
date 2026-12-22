package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func samples(minutes int, count int, competency string) []durationObservation {
	out := make([]durationObservation, count)
	for i := range out {
		out[i] = durationObservation{Minutes: minutes, ClientID: int64(i%5 + 1), Competency: competency}
	}
	return out
}

func forecastTariff() (catalogService, commissionSettings) {
	return catalogService{ID: 1, Name: "Test", Skill: "plumbing", Active: true, Base: 10000, Hourly: 60000, Revision: 3}, commissionSettings{BasisPoints: 1500, Revision: 2}
}

func TestDurationForecastThresholdAndPrivacy(t *testing.T) {
	s, cfg := forecastTariff()
	for _, items := range [][]durationObservation{nil, samples(30, 19, "leaks"), samples(2, 30, "leaks")} {
		f, err := estimateDuration(items, "leaks", s, cfg)
		if err != nil || f.Status != "insufficient" || f.Suggested != nil || f.Samples != 0 {
			t.Fatalf("%+v %v", f, err)
		}
	}
	items := samples(30, 40, "leaks")
	for i := range items {
		items[i].ClientID = 1
	}
	f, err := estimateDuration(items, "leaks", s, cfg)
	if err != nil || f.Status != "insufficient" {
		t.Fatalf("%+v %v", f, err)
	}
	raw, _ := json.Marshal(f)
	if strings.Contains(string(raw), "client") || strings.Contains(string(raw), "samples") {
		t.Fatal(string(raw))
	}
}

func TestDurationForecastNearestRankAndTariff(t *testing.T) {
	s, cfg := forecastTariff()
	items := samples(30, 5, "leaks")
	items = append(items, samples(47, 5, "leaks")...)
	items = append(items, samples(70, 5, "leaks")...)
	items = append(items, samples(100, 5, "leaks")...)
	f, err := estimateDuration(items, "leaks", s, cfg)
	if err != nil || f.Status != "available" || f.Scope != "competency" || f.Samples != 20 {
		t.Fatalf("%+v %v", f, err)
	}
	if *f.Lower != 30 || *f.Median != 47 || *f.Upper != 70 || *f.Suggested != 60 {
		t.Fatal("wrong empirical quantiles or rounding")
	}
	if *f.PriceLower != 40000 || *f.PriceSuggested != 70000 || *f.PriceUpper != 80000 || f.TariffRevision != "3:2" {
		t.Fatal("price must use current tariff")
	}
}

func TestDurationForecastFallbackAndLongJobs(t *testing.T) {
	s, cfg := forecastTariff()
	items := append(samples(32, 10, "leaks"), samples(120, 10, "drain")...)
	f, err := estimateDuration(items, "leaks", s, cfg)
	if err != nil || f.Scope != "service" || *f.Suggested != 45 {
		t.Fatalf("%+v %v", f, err)
	}
	f, err = estimateDuration(samples(600, 20, "leaks"), "leaks", s, cfg)
	if err != nil || f.Status != "outside_limit" || f.Suggested != nil || f.PriceSuggested != nil || f.PriceUpper != nil {
		t.Fatalf("%+v %v", f, err)
	}
}

func TestDemandUsesCompleteWeeksAndZeroDays(t *testing.T) {
	now := time.Date(2026, 12, 20, 20, 0, 0, 0, time.UTC) // Sunday
	first := now.AddDate(0, 0, -90)
	start, end := demandPeriod(now, &first)
	if start.Weekday() != time.Monday || end.Weekday() != time.Monday || int(end.Sub(start)/(7*24*time.Hour)) != 8 {
		t.Fatal(start, end)
	}
	data := map[string]int64{}
	for d := start; d.Before(end); d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Monday {
			data[d.Format("2006-01-02")] = 4
		}
	}
	data["2026-12-20"] = 1000 // current incomplete week excluded
	f := predictDemand(now, start, end, data)
	if f.Status != "available" || len(f.Days) != 7 || f.Days[0].Date != "2026-12-21" || f.Days[0].Expected != 4 || f.Days[1].Expected != 0 {
		t.Fatalf("%+v", f)
	}
}

func TestDemandRefusesShortOrSparseHistory(t *testing.T) {
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	first := now.AddDate(0, 0, -14)
	start, end := demandPeriod(now, &first)
	if f := predictDemand(now, start, end, map[string]int64{start.Format("2006-01-02"): 100}); f.Status != "insufficient" || len(f.Days) != 0 {
		t.Fatal(f)
	}
	first = now.AddDate(0, 0, -90)
	start, end = demandPeriod(now, &first)
	if f := predictDemand(now, start, end, nil); f.Status != "insufficient" {
		t.Fatal(f)
	}
}

func TestForecastRoutesRejectBeforeDatabase(t *testing.T) {
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("account", account{Role: c.GetHeader("Test-Role")}); c.Next() })
	api := router.Group("/api/v1")
	forecastRoutes(api, nil)
	demandRoutes(api, nil)
	cases := []struct {
		role, method, path, body string
		status                   int
	}{
		{"executor", "POST", "/catalog/forecast", "{}", 403},
		{"client", "POST", "/catalog/forecast", `{"service_id":1,"provider_preference":"other"}`, 400},
		{"client", "POST", "/catalog/forecast", `{"service_id":1,"provider_preference":"any","competency":"unknown"}`, 400},
		{"client", "GET", "/admin/demand-forecast", "", 403},
		{"executor", "GET", "/admin/demand-forecast", "", 403},
		{"admin", "GET", "/admin/demand-forecast?skill=unknown", "", 400},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, "/api/v1"+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Test-Role", tc.role)
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, req)
		if recorder.Code != tc.status {
			t.Fatalf("%s %s: %d != %d", tc.role, tc.path, recorder.Code, tc.status)
		}
	}
}
