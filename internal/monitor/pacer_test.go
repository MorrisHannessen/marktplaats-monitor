package monitor

import (
	"context"
	"testing"
	"time"
)

func TestPacerKeepsToTelegramsLimits(t *testing.T) {
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	var slept []time.Duration
	p := &Pacer{Now: func() time.Time { return now }, Sleep: func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	}}
	wait := func(chat int64) time.Duration {
		t.Helper()
		slept = nil
		if err := p.Wait(context.Background(), chat); err != nil {
			t.Fatal(err)
		}
		if len(slept) == 0 {
			return 0
		}
		return slept[0]
	}
	if d := wait(1); d != 0 {
		t.Fatal("the first message waited", d)
	}
	// Another chat waits only for the bot's limit.
	if d := wait(2); d != perBotGap {
		t.Fatal(d)
	}
	// The same chat waits a second from its last message.
	if d := wait(1); d != perChatGap {
		t.Fatal(d)
	}
	// Time passes; nothing waits any more.
	now = now.Add(5 * time.Second)
	if d := wait(1); d != 0 {
		t.Fatal(d)
	}
}

func TestPacerStopsWithTheContext(t *testing.T) {
	p := &Pacer{Now: time.Now, Sleep: noSleep}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if p.Wait(ctx, 1) == nil {
		t.Fatal("waited on a cancelled context")
	}
}
