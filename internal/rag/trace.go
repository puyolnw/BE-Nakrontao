package rag

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"
)

// Call is one request to an AI service. It never carries text from the visitor.
type Call struct {
	Model             string
	Free              bool // made with the account that costs nothing
	Embedding         bool
	In, Out, Thinking int // tokens; Out includes Thinking
	Took              time.Duration
	Err               string // "" when it succeeded, otherwise a short code such as quota or timeout
}

// Meter is told about every request to an AI service.
type Meter func(ctx context.Context, c Call)

func (m Meter) count(ctx context.Context, c Call) {
	if t, ok := ctx.Value(traceKey{}).(*trace); ok {
		t.add(c)
	}
	if m != nil {
		m(ctx, c)
	}
}

type traceKey struct{}

// trace gathers the AI calls behind one visitor question.
type trace struct {
	id    string
	mu    sync.Mutex
	calls []Call
}

func (t *trace) add(c Call) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.calls = append(t.calls, c)
}

// total sums the tokens of the calls and names the model that answered last.
func (t *trace) total() (c Call) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, x := range t.calls {
		if x.Embedding || x.Err != "" {
			continue
		}
		c.Model, c.Free = x.Model, x.Free
		c.In, c.Out, c.Thinking = c.In+x.In, c.Out+x.Out, c.Thinking+x.Thinking
	}
	return c
}

func withTrace(ctx context.Context) (context.Context, *trace) {
	b := make([]byte, 8)
	rand.Read(b)
	t := &trace{id: hex.EncodeToString(b)}
	return context.WithValue(ctx, traceKey{}, t), t
}

// TraceID names the visitor question a call belongs to, or "" for other work.
func TraceID(ctx context.Context) string {
	if t, ok := ctx.Value(traceKey{}).(*trace); ok {
		return t.id
	}
	return ""
}

// failure turns an error into a short code; the message itself could hold an address or a key.
func failure(err error, status int) string {
	var ne net.Error
	switch {
	case err == nil:
		return ""
	case status == http.StatusTooManyRequests:
		return "quota"
	case status != 0 && status != http.StatusOK:
		return fmt.Sprintf("http_%d", status)
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return "timeout"
	case status == http.StatusOK:
		return "bad_reply"
	}
	return "network"
}

// Outcomes of a visitor question.
const (
	OutcomeAnswered = "answered"  // from the site's own articles, with sources
	OutcomeGeneral  = "general"   // from the model's general knowledge
	OutcomePartial  = "partial"   // from the articles, but they lack the particular detail asked for
	OutcomeOffTopic = "off_topic" // not about the shrine or a visit: a kind refusal
	OutcomeNoSource = "no_source" // nothing suitable in the articles
	OutcomeScreened = "screened"  // forbidden or sensitive: a fixed reply
)

func (a Answer) outcome() string {
	switch {
	case a.Screened:
		return OutcomeScreened
	case a.Refused:
		return OutcomeNoSource
	case a.OffTopic:
		return OutcomeOffTopic
	case a.Partial:
		return OutcomePartial
	case a.General:
		return OutcomeGeneral
	}
	return OutcomeAnswered
}

// promptVersion changes whenever the instructions to the model do, so answers can be compared fairly.
var promptVersion = func() string {
	sum := sha256.Sum256([]byte(chatSystemPrompt + chatRules + generalPrompt))
	return hex.EncodeToString(sum[:4])
}()

func retrievalJSON(hits []Hit) []byte {
	type found struct {
		Doc string  `json:"doc"`
		Kw  float64 `json:"kw"`
		Vec float64 `json:"vec"`
	}
	list := make([]found, 0, len(hits))
	for _, h := range hits {
		list = append(list, found{h.DocCode, h.KwSim, h.VecSim})
	}
	b, _ := json.Marshal(list)
	return b
}
