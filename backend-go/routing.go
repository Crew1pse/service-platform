package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"time"
)

type point struct {
	Lat float64
	Lon float64
}

func (p point) valid() bool {
	return !math.IsNaN(p.Lat) && !math.IsNaN(p.Lon) && math.Abs(p.Lat) <= 90 && math.Abs(p.Lon) <= 180
}
func estimateMinutes(a, b point) int {
	const rad = math.Pi / 180
	h := math.Pow(math.Sin((b.Lat-a.Lat)*rad/2), 2) + math.Cos(a.Lat*rad)*math.Cos(b.Lat*rad)*math.Pow(math.Sin((b.Lon-a.Lon)*rad/2), 2)
	km := 6371 * 2 * math.Asin(math.Sqrt(math.Min(1, math.Max(0, h))))
	return int(math.Ceil(km * 1.35 / 30 * 60))
}

// OSRM table returns travel durations in seconds; unavailable routes stay nil.
func routeTable(ctx context.Context, workers, orders []point) ([][]*float64, error) {
	if len(workers) == 0 || len(orders) == 0 {
		return nil, fmt.Errorf("empty routing matrix")
	}
	base := os.Getenv("OSRM_URL")
	if base == "" {
		return nil, fmt.Errorf("OSRM disabled")
	}
	coords := ""
	sources := ""
	destinations := ""
	for i, p := range append(append([]point{}, workers...), orders...) {
		if i > 0 {
			coords += ";"
		}
		coords += fmt.Sprintf("%.6f,%.6f", p.Lon, p.Lat)
		if i < len(workers) {
			if sources != "" {
				sources += ";"
			}
			sources += fmt.Sprint(i)
		} else {
			if destinations != "" {
				destinations += ";"
			}
			destinations += fmt.Sprint(i)
		}
	}
	req, e := http.NewRequestWithContext(ctx, "GET", base+"/table/v1/driving/"+coords+"?sources="+sources+"&destinations="+destinations, nil)
	if e != nil {
		return nil, e
	}
	res, e := (&http.Client{Timeout: 4 * time.Second}).Do(req)
	if e != nil {
		return nil, e
	}
	defer res.Body.Close()
	var out struct {
		Code      string
		Durations [][]*float64
	}
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&out) != nil || out.Code != "Ok" || len(out.Durations) != len(workers) {
		return nil, fmt.Errorf("invalid OSRM response")
	}
	for _, r := range out.Durations {
		if len(r) != len(orders) {
			return nil, fmt.Errorf("invalid OSRM dimensions")
		}
	}
	return out.Durations, nil
}
