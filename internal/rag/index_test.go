package rag

import (
	"context"
	"testing"
)

type countingEmbedder struct{ n int }

func (c *countingEmbedder) Name() string { return "counting" }
func (c *countingEmbedder) Embed(_ context.Context, ts []string) ([][]float32, error) {
	c.n += len(ts)
	return HashEmbedder{}.Embed(context.Background(), ts)
}

func TestEmbedNewOnlyEmbedsNewText(t *testing.T) {
	e := &countingEmbedder{}
	cache, err := embedNew(context.Background(), e, []string{"ก", "ข", "ก"}, nil)
	if err != nil || e.n != 2 {
		t.Fatalf("embedded %d texts, err %v", e.n, err)
	}
	out, err := embedNew(context.Background(), e, []string{"ข", "ค"}, cache)
	if err != nil || e.n != 3 || len(out) != 2 || out["ข"] == nil || out["ค"] == nil {
		t.Fatalf("embedded %d texts, out %d, err %v", e.n, len(out), err)
	}
}
