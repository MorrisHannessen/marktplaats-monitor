package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/store"
)

// fakeStore is the part of the store RunStep uses, in memory. Like the real
// one, it refuses a step that didn't see the last event, and stores a reason
// or question event for what it applies.
type fakeStore struct {
	mode     string // the rules' mode; auto when ""
	changed  int    // ApplyStep answers ErrThreadChanged this many times first
	stepDone bool   // ApplyStep answers ErrStepDone
	applied  []buyer.Step
	nexts    []*time.Time
	asked    []buyer.Question
	released []*time.Time
	events   []store.Event
	caps     store.Caps
	// overCap makes ApplyStep answer ErrBuyerSpendCap for a bid this many
	// times first (#83).
	overCap int
}

func (f *fakeStore) BuyerCaps(context.Context, string, string, time.Time) (store.Caps, error) {
	return f.caps, nil
}

func (f *fakeStore) add(kind, actor string, at time.Time) {
	f.events = append(f.events, store.Event{Seq: int64(len(f.events) + 1), Kind: kind, Actor: actor, AtMS: at.UnixMilli()})
}

func (f *fakeStore) last() int64 {
	if len(f.events) == 0 {
		return 0
	}
	return f.events[len(f.events)-1].Seq
}

func (f *fakeStore) ClaimNegotiation(context.Context, string, time.Time, time.Duration) (store.ClaimedNegotiation, error) {
	return store.ClaimedNegotiation{ID: "n", ClaimID: "c", Account: "a", WatchID: "w", ItemID: "m1"}, nil
}
func (f *fakeStore) BuyRules(context.Context, string, string) (store.BuyRulesView, error) {
	r := config.DefaultBuyRules()
	r.Mode = config.BuyModeAuto
	if f.mode != "" {
		r.Mode = f.mode
	}
	return store.BuyRulesView{Rules: r}, nil
}
func (f *fakeStore) BuyerAccount(context.Context, string) (store.BuyerAccountView, error) {
	return store.BuyerAccountView{}, nil
}
func (f *fakeStore) UpdateRules(context.Context, string, string, config.BuyRules, time.Time) (bool, error) {
	return false, nil
}
func (f *fakeStore) NegotiationDetail(context.Context, string, string, time.Time) (store.NegotiationDetail, error) {
	return store.NegotiationDetail{Events: append([]store.Event(nil), f.events...)}, nil
}
func (f *fakeStore) ApplyStep(_ context.Context, _, _ string, step buyer.Step, next *time.Time, now time.Time) error {
	if f.stepDone {
		return store.ErrStepDone
	}
	if f.changed > 0 {
		f.changed--
		f.add("message_in", "seller", now)
		return store.ErrThreadChanged
	}
	if step.SeenSeq < f.last() {
		return store.ErrThreadChanged
	}
	if f.overCap > 0 && len(step.Send) > 0 {
		f.overCap--
		return store.ErrBuyerSpendCap
	}
	f.applied, f.nexts = append(f.applied, step), append(f.nexts, next)
	if step.Reason != "" {
		f.add("reason", "ai", now)
	}
	return nil
}
func (f *fakeStore) Ask(_ context.Context, _, _ string, q buyer.Question, now time.Time) (store.Approval, error) {
	f.asked = append(f.asked, q)
	f.add("question", "ai", now)
	return store.Approval{}, nil
}
func (f *fakeStore) ReleaseNegotiation(_ context.Context, _, _ string, next *time.Time, _ time.Time) error {
	f.released = append(f.released, next)
	return nil
}

var now = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

func run(t *testing.T, f *fakeStore, a Func) Outcome {
	t.Helper()
	out, err := Runner{Store: f, Agent: a, Worker: "test", Lease: time.Hour}.RunStep(t.Context(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.released) != 1 {
		t.Fatalf("released %d times, want once", len(f.released))
	}
	return out
}

func TestRunStepReadsAChangedThreadAgain(t *testing.T) {
	f := &fakeStore{changed: 2, events: []store.Event{{Seq: 1}}}
	seen := []int64{}
	out := run(t, f, func(_ context.Context, s Situation) (Decision, error) {
		seen = append(seen, s.LastSeq())
		return Decision{Step: &buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Hoi"}}}, Usage: Usage{CostMicroUSD: 5}}, nil
	})
	if out.Kind != "step" || len(f.applied) != 1 || f.applied[0].SeenSeq != 3 || len(seen) != 3 {
		t.Fatalf("outcome %s, applied %+v, decided on %v", out.Kind, f.applied, seen)
	}
	// The two decisions thrown away cost as much as the one kept.
	if out.Usage.CostMicroUSD != 15 {
		t.Fatalf("usage %+v, want the three decisions", out.Usage)
	}
	// No timer from the agent: DefaultNext, stored with the step and the release.
	if want := now.Add(DefaultNext); f.nexts[0] == nil || !f.nexts[0].Equal(want) || !f.released[0].Equal(want) {
		t.Fatalf("next %v, released %v", f.nexts[0], f.released[0])
	}
}

// A thread that keeps changing is let go until Retry, not now, with a reason
// the cap counts.
func TestRunStepGivesUpOnAThreadThatKeepsChanging(t *testing.T) {
	f := &fakeStore{changed: 3}
	decided := 0
	out := run(t, f, func(context.Context, Situation) (Decision, error) {
		decided++
		return Decision{Step: &buyer.Step{Reason: "x"}}, nil
	})
	if out.Kind != "changed" || decided != rereads+1 || !f.released[0].Equal(now.Add(Retry)) {
		t.Fatalf("outcome %s, decided %d, released %v", out.Kind, decided, f.released[0])
	}
	if len(f.applied) != 1 || f.applied[0].Reason == "x" || len(f.applied[0].Send) != 0 {
		t.Fatalf("applied %+v, want only the reason it gave up", f.applied)
	}
}

// A failed or unclear decision applies nothing but its reason, and looks
// again later.
func TestRunStepFailsClosed(t *testing.T) {
	step := &buyer.Step{Reason: "x"}
	soon := now.Add(time.Second)
	for name, d := range map[string]Func{
		"error":   func(context.Context, Situation) (Decision, error) { return Decision{}, errors.New("model down") },
		"nothing": func(context.Context, Situation) (Decision, error) { return Decision{}, nil },
		"two": func(context.Context, Situation) (Decision, error) {
			return Decision{Step: step, Wait: &Wait{Until: now.Add(time.Hour)}}, nil
		},
		"pastWait": func(context.Context, Situation) (Decision, error) { return Decision{Wait: &Wait{Until: now}}, nil },
		"soonWait": func(context.Context, Situation) (Decision, error) { return Decision{Wait: &Wait{Until: soon}}, nil },
		"soonNext": func(context.Context, Situation) (Decision, error) { return Decision{Step: step, Next: &now}, nil },
		"sendAtEnd": func(context.Context, Situation) (Decision, error) {
			return Decision{Step: &buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Doei"}}, To: buyer.Stopped}}, nil
		},
	} {
		f := &fakeStore{}
		out := run(t, f, d)
		if out.Kind != "failed" || len(f.asked) != 0 || !f.released[0].Equal(now.Add(Retry)) {
			t.Errorf("%s: outcome %s, asked %d, released %v", name, out.Kind, len(f.asked), f.released[0])
		}
		if len(f.applied) != 1 || f.applied[0].Reason == "x" || len(f.applied[0].Send) != 0 || f.applied[0].To != "" {
			t.Errorf("%s: applied %+v, want only the reason it failed", name, f.applied)
		}
	}
}

func TestRunStepWaitsAndAsks(t *testing.T) {
	f := &fakeStore{events: []store.Event{{Seq: 4}}}
	until := now.Add(6 * time.Hour)
	run(t, f, func(context.Context, Situation) (Decision, error) {
		return Decision{Wait: &Wait{Until: until, Reason: "geen antwoord"}}, nil
	})
	if len(f.applied) != 1 || f.applied[0].Reason != "geen antwoord" || len(f.applied[0].Send) != 0 || f.applied[0].SeenSeq != 4 || !f.released[0].Equal(until) {
		t.Fatalf("wait: %+v released %v", f.applied, f.released[0])
	}
	f = &fakeStore{events: []store.Event{{Seq: 2}}}
	run(t, f, func(context.Context, Situation) (Decision, error) {
		return Decision{Question: &buyer.Question{Kind: buyer.AboutPrice, ExpiresAt: now.Add(time.Hour)}}, nil
	})
	if len(f.asked) != 1 || f.asked[0].Step.SeenSeq != 2 || f.released[0] != nil {
		t.Fatalf("question: %+v released %v", f.asked, f.released[0])
	}
	// A step that ends the negotiation needs no timer.
	f = &fakeStore{}
	run(t, f, func(context.Context, Situation) (Decision, error) {
		return Decision{Step: &buyer.Step{To: buyer.Stopped, Reason: "opgegeven"}}, nil
	})
	if f.nexts[0] != nil {
		t.Fatalf("a final step got the timer %v", f.nexts[0])
	}
}

// A step the store's spend caps refuse becomes a question that holds it, and
// the agent sees what the caps leave (#83).
func TestRunStepAsksOverTheSpendCap(t *testing.T) {
	room := int64(5000)
	f := &fakeStore{overCap: 1, caps: store.Caps{Messages: 3, Bids: 2, SpendRoom: &room}}
	bid := &buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: 9000}}, Reason: "bod"}
	out := run(t, f, func(_ context.Context, s Situation) (Decision, error) {
		if s.CapsLeft == nil || s.CapsLeft.Bids != 2 || *s.CapsLeft.SpendRoom != room {
			t.Errorf("caps left %+v", s.CapsLeft)
		}
		return Decision{Step: bid}, nil
	})
	if out.Kind != "question" || len(f.applied) != 0 || len(f.asked) != 1 || f.asked[0].Kind != buyer.AboutPrice ||
		!f.asked[0].SpendsMoney || f.asked[0].Step.Send[0].AmountCents != 9000 {
		t.Fatalf("over the cap: outcome %s, applied %+v, asked %+v", out.Kind, f.applied, f.asked)
	}
}

// In "ask me everything" the runner asks before any step, whatever the agent
// decided; with the rules off it doesn't decide at all.
func TestRunStepHoldsToTheMode(t *testing.T) {
	f := &fakeStore{mode: config.BuyModeAsk}
	send := &buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Hoi"}}, Reason: "openingsbod"}
	out := run(t, f, func(context.Context, Situation) (Decision, error) { return Decision{Step: send}, nil })
	if out.Kind != "question" || len(f.applied) != 0 || len(f.asked) != 1 || f.asked[0].Kind != buyer.AboutConfirm ||
		len(f.asked[0].Step.Send) != 1 || !f.asked[0].ExpiresAt.Equal(now.Add(AskFor)) {
		t.Fatalf("ask: outcome %s, applied %+v, asked %+v", out.Kind, f.applied, f.asked)
	}
	f = &fakeStore{mode: config.BuyModeOff}
	out = run(t, f, func(context.Context, Situation) (Decision, error) {
		t.Fatal("decided with the rules off")
		return Decision{}, nil
	})
	if out.Kind != "off" || len(f.applied)+len(f.asked) != 0 || !f.released[0].Equal(now.Add(DefaultNext)) {
		t.Fatalf("off: outcome %s, released %v", out.Kind, f.released[0])
	}
}

// A claim that stored its step already lets go without a timer, keeping the
// one that step set.
func TestRunStepLetsGoAfterItsStep(t *testing.T) {
	f := &fakeStore{stepDone: true}
	out := run(t, f, func(context.Context, Situation) (Decision, error) {
		return Decision{Step: &buyer.Step{Reason: "x"}}, nil
	})
	if out.Kind != "lost" || f.released[0] != nil {
		t.Fatalf("outcome %s, released %v", out.Kind, f.released[0])
	}
}

// The hard cap holds against an agent that looks again as soon as it may,
// and against a seller who writes during every decision: a day of claims
// every minute calls the agent at most 3 × MaxStepsPerDay times.
func TestRunStepCapsTheDecisionsPerDay(t *testing.T) {
	for name, sellerWrites := range map[string]bool{"eager agent": false, "seller writes all the time": true} {
		f := &fakeStore{}
		decided := 0
		runner := Runner{Store: f, Worker: "test", Lease: time.Hour, Agent: Func(func(_ context.Context, s Situation) (Decision, error) {
			decided++
			if sellerWrites {
				f.add("message_in", "seller", s.Now)
			}
			next := s.Now.Add(MinNext)
			return Decision{Step: &buyer.Step{Reason: "nog eens"}, Next: &next, Usage: Usage{CostMicroUSD: 1}}, nil
		})}
		capped := 0
		var lastRelease *time.Time
		for at := now; at.Before(now.Add(24 * time.Hour)); at = at.Add(time.Minute) {
			out, err := runner.RunStep(t.Context(), at)
			if err != nil {
				t.Fatal(err)
			}
			if out.Kind == "capped" {
				capped++
				lastRelease = f.released[len(f.released)-1]
			}
		}
		perClaim := 1
		if sellerWrites {
			perClaim = rereads + 1
		}
		if decided != MaxStepsPerDay*perClaim || capped == 0 {
			t.Errorf("%s: decided %d times, want %d; capped %d claims", name, decided, MaxStepsPerDay*perClaim, capped)
		}
		// A capped claim sleeps until the oldest step leaves the window.
		if lastRelease == nil || !lastRelease.Equal(now.Add(24*time.Hour)) {
			t.Errorf("%s: capped until %v, want %v", name, lastRelease, now.Add(24*time.Hour))
		}
	}
}
