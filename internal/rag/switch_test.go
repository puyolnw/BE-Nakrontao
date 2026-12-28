package rag

import (
	"context"
	"testing"
	"time"
)

type fakeLLM struct {
	name  string
	err   error
	calls int
}

func (f *fakeLLM) Name() string { return f.name }
func (f *fakeLLM) Complete(context.Context, string, string) (string, error) {
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	return f.name, nil
}

func TestSwitch(t *testing.T) {
	free, paid := &fakeLLM{name: "free"}, &fakeLLM{name: "paid"}
	s := &Switch{Free: free, Paid: paid, Choice: &Choice{}}
	ask := func(want string) {
		t.Helper()
		if got, _ := s.Complete(context.Background(), "", ""); got != want {
			t.Fatalf("answered by %q, want %q", got, want)
		}
	}
	ask("free")
	free.err = ErrBusy
	ask("paid")
	n := free.calls
	ask("paid")
	if free.calls != n {
		t.Fatal("the free account was asked again during its pause")
	}
	free.err = nil
	s.Choice.until = time.Now().Add(-time.Second)
	ask("free")

	s.Choice.Set(PaidOnly)
	n = free.calls
	ask("paid")
	if free.calls != n || s.Name() != "paid" {
		t.Fatal("paid only must not touch the free account")
	}
}

func TestChoicePauseGrowsToAnHour(t *testing.T) {
	c := &Choice{}
	for range 10 {
		c.result(false)
	}
	if c.pause != time.Hour {
		t.Fatalf("pause = %v", c.pause)
	}
	c.result(true)
	if c.resting() || c.pause != 0 {
		t.Fatal("a good answer ends the pause")
	}
}
