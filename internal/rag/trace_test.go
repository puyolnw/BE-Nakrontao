package rag

import (
	"context"
	"errors"
	"testing"
)

func TestTraceTotal(t *testing.T) {
	ctx, tr := withTrace(context.Background())
	var m Meter // a missing meter must not lose the trace
	m.count(ctx, Call{Model: "embed", Embedding: true, In: 9})
	m.count(ctx, Call{Model: "lite", Free: true, Err: "quota"})
	m.count(ctx, Call{Model: "flash", In: 10, Out: 5, Thinking: 2})
	m.count(ctx, Call{Model: "flash", In: 1, Out: 1})
	if got := tr.total(); got.Model != "flash" || got.Free || got.In != 11 || got.Out != 6 || got.Thinking != 2 {
		t.Fatalf("total = %+v", got)
	}
	if TraceID(ctx) != tr.id || TraceID(context.Background()) != "" {
		t.Fatal("trace id")
	}
}

func TestFailure(t *testing.T) {
	for _, c := range []struct {
		err    error
		status int
		want   string
	}{
		{nil, 200, ""}, {ErrBusy, 429, "quota"}, {errors.New("x"), 503, "http_503"},
		{context.DeadlineExceeded, 0, "timeout"}, {context.Canceled, 0, "cancelled"},
		{errors.New("x"), 200, "bad_reply"}, {errors.New("dial"), 0, "network"},
	} {
		if got := failure(c.err, c.status); got != c.want {
			t.Errorf("failure(%v, %d) = %q, want %q", c.err, c.status, got, c.want)
		}
	}
}

func TestOutcome(t *testing.T) {
	for want, a := range map[string]Answer{
		OutcomeAnswered: {}, OutcomeGeneral: {General: true}, OutcomeNoSource: {Refused: true}, OutcomePartial: {Partial: true}, OutcomeOffTopic: {OffTopic: true},
		OutcomeScreened: shape("th", "x", Answer{Answer: playDumbToken}),
	} {
		if got := a.outcome(); got != want {
			t.Errorf("outcome = %q, want %q", got, want)
		}
	}
}

func TestTakeMark(t *testing.T) {
	for in, want := range map[string]string{
		"PARTIAL\nThe fee is not recorded.": "The fee is not recorded.",
		"[PARTIAL]: The fee":                "The fee",
		"OFF_TOPic I only help you.":        "I only help you.",
		"Partial\nThe fee":                  "The fee",
		"OFF_TOPIC\n\nI only help here.":    "I only help here.",
		"A partial answer.":                 "A partial answer.",
	} {
		got, partial, off := takeMark(upperMarks(in))
		if got != want || (partial || off) != (in != want) {
			t.Errorf("takeMark(%q) = %q %v %v", in, got, partial, off)
		}
	}
}

// An insult or a recipe flagged by mistake is put right; an unclear second opinion keeps the hotline.
func TestJudged(t *testing.T) {
	flagged := Answer{Answer: crisisReplies["en"], Refused: true, Screened: true}
	for word, want := range map[string]string{
		"INSULT": apologies["en"], "other.": redirects["en"], "DESPAIR": crisisReplies["en"], "": crisisReplies["en"], "I think so": crisisReplies["en"],
	} {
		a := judged("en", "x", word, flagged)
		if a.Answer != want || a.Screened != (want == crisisReplies["en"]) {
			t.Errorf("judged(%q) = %+v", word, a)
		}
	}
}
