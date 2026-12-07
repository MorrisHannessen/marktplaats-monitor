package main

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer/agent"
	"marktplaats-monitor/internal/store"
)

func TestRunBuyerOff(t *testing.T) {
	// Started by mistake, it does nothing: no store is touched.
	for _, v := range []string{"", "off", "1", "ON"} {
		err := runBuyer(t.Context(), nil, func(k string) string {
			if k == "BUYER_AGENT" {
				return v
			}
			return ""
		})
		if err == nil || !strings.Contains(err.Error(), "BUYER_AGENT=on") {
			t.Errorf("BUYER_AGENT=%q: %v", v, err)
		}
	}
}

// steps answers each RunStep with the next error, and cancels after n.
type steps struct {
	calls  atomic.Int32
	errs   []error
	cancel context.CancelFunc
}

func (s *steps) RunStep(context.Context, time.Time) (agent.Outcome, error) {
	n := int(s.calls.Add(1))
	if n >= len(s.errs) {
		s.cancel()
	}
	return agent.Outcome{}, s.errs[min(n, len(s.errs))-1]
}

func TestBuyerLoop(t *testing.T) {
	// Idle, a failure and a step all go on to the next; a cancelled context
	// ends the loop, also while it rests.
	ctx, cancel := context.WithCancel(t.Context())
	s := &steps{errs: []error{store.ErrNoNegotiation, errors.New("boom"), nil}, cancel: cancel}
	done := make(chan struct{})
	go func() { buyerLoop(ctx, s, time.Millisecond); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop doesn't stop")
	}
	if got := s.calls.Load(); got != 3 {
		t.Fatalf("%d steps, want 3", got)
	}

	ctx, cancel = context.WithCancel(t.Context())
	s = &steps{errs: []error{store.ErrNoNegotiation, store.ErrNoNegotiation}, cancel: func() {}}
	done = make(chan struct{})
	go func() { buyerLoop(ctx, s, time.Hour); close(done) }()
	time.Sleep(10 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a resting loop doesn't stop on cancel")
	}
}
