package insights

import (
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

// A visit at 00:01 Thai time on the 27th is still the 26th in UTC; it must count on the 27th.
func TestDateRangeUsesThaiDays(t *testing.T) {
	from, to := dateRange(httptest.NewRequest("GET", "/x?from=2026-12-27&to=2026-12-27", nil))
	visit := time.Date(2026, 12, 26, 17, 1, 0, 0, time.UTC)
	if visit.Before(from) || !visit.Before(to) {
		t.Fatalf("visit %v not inside %v..%v", visit, from, to)
	}
	if to.Sub(from) != 24*time.Hour {
		t.Fatalf("one day requested, got %v", to.Sub(from))
	}
}

func TestSurveyRowOneColumnPerQuestion(t *testing.T) {
	got := surveyRow([]string{"1", "2026-12-27 00:01", "th"}, map[string]any{"gender": "หญิง"},
		map[string]any{"1": float64(4), "3": float64(5)}, []string{"1", "2", "3"}, "=1+1")
	want := []string{"1", "2026-12-27 00:01", "th", "", "หญิง", "", "", "4", "", "5", "'=1+1"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
}
