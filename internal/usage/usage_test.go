package usage

import (
	"math"
	"testing"
)

func TestCost(t *testing.T) {
	for _, c := range []struct {
		model, day string
		in, out    int64
		want       float64
		ok         bool
	}{
		{"gemini-3.8-flash", "2026-12-31", 1e6, 1e6, 4.50, true},
		{"gemini-3.8-flash", "2027-01-01", 1e6, 1e6, 9.00, true},
		{"gemini-embedding-001", "2027-05-01", 2e6, 0, 0.30, true},
		{"gemini-3.8-flash (free)", "2027-01-01", 1e6, 1e6, 0, true},
		{"unknown-model", "2027-01-01", 1e6, 1e6, 0, false},
	} {
		if got, ok := cost(c.model, c.day, c.in, c.out); ok != c.ok || math.Abs(got-c.want) > 1e-9 {
			t.Errorf("cost(%s, %s) = %v %v, want %v %v", c.model, c.day, got, ok, c.want, c.ok)
		}
	}
}

func TestEveryOptionHasAPrice(t *testing.T) {
	for _, o := range options {
		if _, ok := cost(o.ID, "2026-12-28", 1, 1); !ok {
			t.Errorf("%s can be chosen but has no price", o.ID)
		}
	}
}

func TestCheckMode(t *testing.T) {
	h := &Handler{Model: "gemini-3.8-flash"}
	for _, c := range []struct {
		m  Mode
		ok bool
	}{
		{Mode{"paid", "gemini-3.5-flash-lite", "gemini-4-carbon"}, true},
		{Mode{"free_first", "gemini-4-carbon", "gemini-3.8-flash"}, false}, // no free tier
		{Mode{"free_first", "gemini-3.5-flash-lite", "other"}, false},
		{Mode{"other", "gemini-3.5-flash-lite", "gemini-3.8-flash"}, false},
	} {
		if got := h.check(c.m); (got == "") != c.ok {
			t.Errorf("check(%+v) = %q", c.m, got)
		}
	}
	if (&Handler{Model: "llama"}).check(Mode{"paid", "gemini-3.5-flash-lite", "gemini-3.8-flash"}) == "" {
		t.Error("another service must not accept Gemini models")
	}
}
