package rag

import "testing"

func TestWithPages(t *testing.T) {
	pages := map[string]sitePage{
		"K-002":   {"/articles/26", "Festival", true},
		"EVENT-4": {"/calendar#e4", "Procession", false},
	}
	// An event answer keeps its own source and gets the retrieved article as further reading.
	out, rel := withPages([]Hit{{DocCode: "EVENT-4"}}, []Hit{{DocCode: "EVENT-4"}, {DocCode: "FAQ-9"}, {DocCode: "K-002"}}, pages)
	if out[0].URL != "/calendar#e4" || len(rel) != 1 || rel[0].URL != "/articles/26" {
		t.Fatalf("got %+v %+v", out, rel)
	}
	// An article answer needs no further reading.
	if out, rel = withPages([]Hit{{DocCode: "K-002"}}, []Hit{{DocCode: "K-002"}}, pages); out[0].Title != "Festival" || rel != nil {
		t.Fatalf("got %+v %+v", out, rel)
	}
	// A source without a page stays listed, just not as a link.
	if out, _ = withPages([]Hit{{DocCode: "FAQ-9", Title: "Q"}}, nil, pages); out[0].URL != "" || out[0].Title != "Q" {
		t.Fatalf("got %+v", out)
	}
}
