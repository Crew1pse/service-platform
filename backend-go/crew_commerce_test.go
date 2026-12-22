package main

import "testing"

func TestCrewQuoteReconcilesAndBindsTariffs(t *testing.T) {
	in := crewQuoteInput{[]int64{1, 2}, []string{"plumbing", "electrical"}, 30, "company"}
	services := []catalogService{
		{ID: 1, Name: "Plumbing", Skill: "plumbing", Base: 45000, Hourly: 120000, Active: true, Revision: 1},
		{ID: 2, Name: "Electrical", Skill: "electrical", Base: 50000, Hourly: 130000, Active: true, Revision: 1},
	}
	platform, org := commissionSettings{1500, 1}, organizationRate{1000, 1}
	q, err := calculateCrewQuote(in, services, platform, org)
	if err != nil {
		t.Fatal(err)
	}
	if q.Gross != 220000 || q.Commission != 33000 || q.Organization != 18700 || q.Net != 168300 {
		t.Fatalf("unexpected allocation: %+v", q)
	}
	for _, l := range q.Lines {
		if l.Gross != l.Commission+l.Organization+l.Net {
			t.Fatal("unbalanced line")
		}
	}
	repeat, err := calculateCrewQuote(in, services, platform, org)
	if err != nil || repeat.Revision != q.Revision {
		t.Fatal("unstable revision")
	}
	org.Revision++
	changed, err := calculateCrewQuote(in, services, platform, org)
	if err != nil || changed.Revision == q.Revision {
		t.Fatal("organization revision not bound")
	}
	in.Kind = "team"
	changed, err = calculateCrewQuote(in, services, platform, org)
	if err != nil || changed.Revision == repeat.Revision {
		t.Fatal("provider kind not bound")
	}
	in.Skills[0] = "cleaning"
	if _, err = calculateCrewQuote(in, services, platform, org); err == nil {
		t.Fatal("wrong skill accepted")
	}
}

func TestCrewQuoteRoundingAndLimits(t *testing.T) {
	in := crewQuoteInput{[]int64{1, 1}, []string{"general", "general"}, 15, "team"}
	for _, prices := range [][2]int64{{0, 1}, {1, 0}, {1, 1}, {100000000, 100000000}} {
		for _, rate := range []int{0, 1, 3333, 5000} {
			for _, orgRate := range []int{0, 1, 3333, 5000} {
				s := catalogService{ID: 1, Name: "Work", Skill: "general", Base: prices[0], Hourly: prices[1], Active: true, Revision: 1}
				q, err := calculateCrewQuote(in, []catalogService{s, s}, commissionSettings{rate, 1}, organizationRate{orgRate, 1})
				if err != nil || q.Gross < 2 || q.Net < 0 || q.Commission < 0 || q.Organization < 0 || q.Gross != q.Net+q.Commission+q.Organization {
					t.Fatalf("invalid rounded allocation %+v %v", q, err)
				}
			}
		}
	}
}
