package recommend

import (
	"math"
	"testing"
)

var places = []Place{
	{ID: 1, Category: "sacred", Lat: 16.2, Lon: 103.3, VisitMinutes: 45, Tags: []string{"shrine"}},
	{ID: 2, Category: "history", Lat: 16.201, Lon: 103.301, VisitMinutes: 30, Tags: []string{"archaeology"}},
	{ID: 3, Category: "food", Lat: 16.202, Lon: 103.302, VisitMinutes: 40},
	{ID: 4, Category: "history", Lat: 16.5, Lon: 103.9, VisitMinutes: 60}, // far away
}

func TestHaversine(t *testing.T) {
	d := Haversine(13.7563, 100.5018, 18.7883, 98.9853) // Bangkok–Chiang Mai ≈ 580 km
	if math.Abs(d-580) > 15 {
		t.Fatalf("got %.1f km", d)
	}
}

func TestBuildRespectsBudgetAndInterests(t *testing.T) {
	p := Build(places, Request{Interests: []string{"history"}, Minutes: 120, Mode: "walk"})
	if p.TotalMinutes > 120 {
		t.Fatalf("over budget: %d", p.TotalMinutes)
	}
	ids := map[int64]bool{}
	for _, s := range p.Stops {
		ids[s.Place.ID] = true
		if len(s.Reasons) == 0 {
			t.Fatal("every stop needs a reason")
		}
	}
	if ids[3] {
		t.Fatal("food was not requested")
	}
	if !ids[1] || !ids[2] {
		t.Fatalf("expected shrine and nearby history site, got %+v", ids)
	}
	if ids[4] {
		t.Fatal("far site cannot fit in a 2h walking plan")
	}
}

func TestBuildNoMatches(t *testing.T) {
	p := Build([]Place{{ID: 9, Category: "stay", VisitMinutes: 10}}, Request{Interests: []string{"food"}, Minutes: 60})
	if len(p.Stops) != 0 || p.Stops == nil {
		t.Fatalf("want empty non-nil stops, got %+v", p.Stops)
	}
}

func TestDriveIsFasterThanWalk(t *testing.T) {
	if travelMinutes(5, "drive") >= travelMinutes(5, "walk") {
		t.Fatal("drive should be faster")
	}
}

// village mirrors the real data: many shrines, one market, nothing for "stay".
func village() []Place {
	ps := []Place{
		{ID: 1, Category: "sacred", Lat: 15.5090, Lon: 103.3793, VisitMinutes: 40, Tags: []string{"sacred", "legend"}},
		{ID: 9, Category: "culture", Lat: 15.5115, Lon: 103.3876, VisitMinutes: 50, Tags: []string{"food", "market"}},
	}
	for i := range 8 {
		ps = append(ps, Place{ID: int64(20 + i), Category: "sacred", Lat: 15.508 + float64(i)*0.0004, Lon: 103.379 + float64(i%3)*0.001, VisitMinutes: 15, Tags: []string{"shrine"}})
	}
	return ps
}

func TestFoodPlanIsNotFilledWithShrines(t *testing.T) {
	p := Build(village(), Request{Interests: []string{"food"}, Minutes: 360, Mode: "drive"})
	if len(p.Stops) != 2 || p.Stops[0].Place.ID != 1 || p.Stops[1].Place.ID != 9 {
		t.Fatalf("want main shrine then market, got %+v", p.Stops)
	}
}

func TestEveryInterestGetsAStopBeforeRepeats(t *testing.T) {
	p := Build(village(), Request{Interests: []string{"sacred", "food"}, Minutes: 100, Mode: "drive"})
	found := false
	for _, s := range p.Stops {
		found = found || s.Place.ID == 9
	}
	if !found || p.TotalMinutes > 100 {
		t.Fatalf("market missing or over budget (%d min): %+v", p.TotalMinutes, p.Stops)
	}
}

func TestReportsInterestsItCannotServe(t *testing.T) {
	p := Build(village(), Request{Interests: []string{"stay", "food"}, Minutes: 60, Mode: "drive"})
	if len(p.Missing) != 1 || p.Missing[0] != "stay" {
		t.Fatalf("missing: %v", p.Missing)
	}
	if len(p.NoTime) != 1 || p.NoTime[0] != "food" {
		t.Fatalf("no time: %v", p.NoTime)
	}
}

func TestFarStartIsIgnored(t *testing.T) {
	lat, lon := 13.75, 100.5 // Bangkok
	p := Build(village(), Request{Interests: []string{"sacred"}, Minutes: 120, Mode: "drive", StartLat: &lat, StartLon: &lon})
	if len(p.Stops) < 2 || p.Stops[0].TravelMin != 0 {
		t.Fatalf("planning from home must still give a plan: %+v", p.Stops)
	}
}
