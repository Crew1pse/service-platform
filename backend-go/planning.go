package main

import (
	"time"
)

const assignmentLock = "SELECT pg_advisory_xact_lock(827341)"

type dispatchOrder struct {
	ID                     int64
	Skill                  string
	Competency             string
	ProviderPreference     string
	Location               point
	HasLocation            bool
	WindowStart, WindowEnd time.Time
	Duration               int
}

type dispatchWorker struct {
	ID                                                int64
	Name, Email                                       string
	Location                                          point
	Skill                                             string
	Competencies                                      []string
	LocationUpdated                                   *time.Time
	Experience                                        map[string]int
	RecentJobs, Successful, Decided, OnTime, Arrivals int
	Online                                            bool
	Rating                                            int
	ShiftStart, ShiftEnd                              time.Time
}

func validSkill(skill string) bool {
	switch skill {
	case "general", "plumbing", "electrical", "cleaning":
		return true
	}
	return false
}

// A single service must fit a
// single active shift and the customer's complete service window.
func serviceTime(now time.Time, o dispatchOrder, w dispatchWorker, eta int) (time.Time, bool) {
	if !o.HasLocation || !w.Online || !supports(o, w) || eta < 0 || eta > 1440 ||
		o.Duration < 15 || o.Duration > 480 || now.Before(w.ShiftStart) || !now.Before(w.ShiftEnd) {
		return time.Time{}, false
	}
	start := now.Add(time.Duration(eta) * time.Minute)
	if start.Before(o.WindowStart) {
		start = o.WindowStart
	}
	finish := start.Add(time.Duration(o.Duration) * time.Minute)
	return start, !finish.After(o.WindowEnd) && !finish.After(w.ShiftEnd)
}
