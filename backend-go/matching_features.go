package main

import (
	"slices"
	"time"
)

// Features are a versioned, numeric snapshot, with no identity, address,
// description or geographic coordinates in the training export.
type matchFeatures struct {
	Qualification   int  `json:"qualification"`
	ETA             int  `json:"eta_minutes"`
	Rating          int  `json:"rating"`
	Experience      int  `json:"experience"`
	RecentJobs      int  `json:"recent_jobs"`
	Successful      int  `json:"successful"`
	Decided         int  `json:"decided"`
	OnTime          int  `json:"on_time"`
	Arrivals        int  `json:"arrivals"`
	ReservedMinutes *int `json:"reserved_minutes,omitempty"`
}

func supports(o dispatchOrder, w dispatchWorker) bool {
	if o.Competency != "" {
		return competencySkills[o.Competency] == o.Skill && slices.Contains(w.Competencies, o.Competency)
	}
	if w.Skill == o.Skill {
		return true
	}
	for _, code := range w.Competencies {
		if competencySkills[code] == o.Skill {
			return true
		}
	}
	return false
}
func featureSnapshot(o dispatchOrder, w dispatchWorker, eta int) matchFeatures {
	qualification := 90
	if o.Competency != "" {
		qualification = 100
	}
	if o.Competency == "" && w.Skill != o.Skill {
		qualification = 80
	}
	return matchFeatures{
		Qualification: qualification, ETA: eta, Rating: w.Rating, Experience: w.Experience[o.Skill],
		RecentJobs: w.RecentJobs, Successful: w.Successful, Decided: w.Decided,
		OnTime: w.OnTime, Arrivals: w.Arrivals,
	}
}

// Only snapshots with a known calendar receive the availability factor.
// A pointer distinguishes a free worker (0) from an old snapshot (missing).
func (f matchFeatures) withReservedMinutes(minutes int) matchFeatures {
	value := min(600, max(0, minutes))
	f.ReservedMinutes = &value
	return f
}

func locationFresh(now time.Time, updated *time.Time) bool {
	return updated != nil && !updated.After(now.Add(time.Minute)) && now.Sub(*updated) <= time.Hour
}
