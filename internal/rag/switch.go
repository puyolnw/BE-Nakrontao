package rag

import (
	"cmp"
	"context"
	"log/slog"
	"sync"
	"time"
)

// Which AI account answers, chosen in the back office.
const (
	PaidOnly  = "paid"
	FreeFirst = "free_first" // the paid account takes over whenever the free one cannot answer
)

// Choice is the current mode, shared by the chat and the translator.
type Choice struct {
	mu   sync.Mutex
	mode string
	free string // model names; "" keeps the configured one
	paid string
	// After a refusal the free account is left alone for a while, so visitors do not wait for it to
	// refuse every question. The pause doubles up to an hour, because a used-up day takes long to reset.
	until time.Time
	pause time.Duration
}

func (c *Choice) Mode() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.mode == "" {
		return FreeFirst
	}
	return c.mode
}

func (c *Choice) Set(mode string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mode, c.until, c.pause = mode, time.Time{}, 0
}

// SetModels picks the models; an empty name keeps the configured one.
func (c *Choice) SetModels(free, paid string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.free, c.paid = free, paid
}

func (c *Choice) FreeModel() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.free
}

func (c *Choice) PaidModel() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.paid
}

// Down tells whether the free account refused the last question it was given.
func (c *Choice) Down() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pause > 0
}

func (c *Choice) resting() bool {
	return !c.RestsUntil().IsZero()
}

// RestsUntil is when the free account is tried again after a refusal; zero when it is not resting.
func (c *Choice) RestsUntil() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Now().Before(c.until) {
		return c.until
	}
	return time.Time{}
}

func (c *Choice) result(ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ok {
		c.until, c.pause = time.Time{}, 0
		return
	}
	c.pause = min(max(c.pause*2, time.Minute), time.Hour)
	c.until = time.Now().Add(c.pause)
}

// freeTimeout leaves the paid account time to answer within the visitor's own limit.
const freeTimeout = 20 * time.Second

// Switch sends each request to the free or the paid account.
type Switch struct {
	Free, Paid LLM
	Choice     *Choice
	// FreeTimeout is how long the free account may take; 0 means freeTimeout.
	FreeTimeout time.Duration
}

func (s *Switch) Name() string {
	if s.Choice.Mode() == PaidOnly {
		return s.Paid.Name()
	}
	return s.Free.Name()
}

func (s *Switch) Complete(ctx context.Context, system, user string) (string, error) {
	if s.Choice.Mode() == FreeFirst && !s.Choice.resting() {
		fctx, cancel := context.WithTimeout(ctx, cmp.Or(s.FreeTimeout, freeTimeout))
		text, err := s.Free.Complete(fctx, system, user)
		cancel()
		if err == nil && text != "" {
			s.Choice.result(true)
			return text, nil
		}
		if ctx.Err() != nil { // the visitor left; says nothing about the free account
			return "", ctx.Err()
		}
		s.Choice.result(false)
		slog.Warn("free AI account did not answer, using the paid one", "err", err)
	}
	return s.Paid.Complete(ctx, system, user)
}
