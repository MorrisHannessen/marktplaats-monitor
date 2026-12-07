package sim

import (
	"context"
	"strings"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/buyer/agent"
	"marktplaats-monitor/internal/buyer/detect"
	"marktplaats-monitor/internal/store"
)

// The scripted stand-in agent: fixed answers per script, the "fake model"
// of #84, until the AI buyer of #78 plugs into the same agent.Agent. Each
// rule looks at the situation, not at how many steps were taken, so a
// seller who writes between the claim and the step is handled.

// Rule is one fixed answer: Then when When holds.
type Rule struct {
	When func(s agent.Situation) bool
	Then func(s agent.Situation) agent.Decision
}

// Scripted is an agent of rules, the first that holds wins. Without one it
// waits a day. In "ask me everything" the runner turns its steps into
// questions, not the stand-in.
func Scripted(rules ...Rule) agent.Agent {
	return agent.Func(func(_ context.Context, s agent.Situation) (agent.Decision, error) {
		d := waitDay(s)
		for _, r := range rules {
			if r.When(s) {
				d = r.Then(s)
				break
			}
		}
		return d, nil
	})
}

func waitDay(s agent.Situation) agent.Decision {
	return agent.Decision{Wait: &agent.Wait{Until: s.Now.Add(24 * time.Hour), Reason: "wacht op de verkoper"}}
}

// lastOf returns the last event of kind, and whether there is one.
func lastOf(s agent.Situation, kinds ...string) (store.Event, bool) {
	for i := len(s.Thread) - 1; i >= 0; i-- {
		for _, k := range kinds {
			if s.Thread[i].Kind == k {
				return s.Thread[i], true
			}
		}
	}
	return store.Event{}, false
}

// handled is the last event the agent answered: its own reason or question.
func handled(s agent.Situation) int64 {
	e, _ := lastOf(s, "reason", "question")
	return e.Seq
}

// fresh holds when the last seller message is newer than the agent's last
// step, and contains one of words (any, when none are given).
func fresh(words ...string) func(agent.Situation) bool {
	return func(s agent.Situation) bool {
		e, ok := lastOf(s, "message_in")
		if !ok || e.Seq < handled(s) {
			return false
		}
		text := detect.Normalize(e.Body)
		if len(words) == 0 {
			return true
		}
		for _, w := range words {
			if strings.Contains(text, w) {
				return true
			}
		}
		return false
	}
}

// answered holds when the user's last answer is newer than the agent's last
// step and is answer.
func answered(answer buyer.Answer) func(agent.Situation) bool {
	return func(s agent.Situation) bool {
		e, ok := lastOf(s, "answer")
		return ok && e.Seq > handled(s) && strings.Contains(string(e.Data), `"answer":"`+string(answer)+`"`)
	}
}

// expired holds when the last question closed without an answer after the
// agent's last step.
func expired(s agent.Situation) bool {
	e, ok := lastOf(s, "question_closed")
	return ok && e.Seq > handled(s) && e.Reason == "expired"
}

// sendFailed holds when an action failed to send after the agent's last
// step.
func sendFailed(s agent.Situation) bool {
	e, ok := lastOf(s, "action_failed")
	return ok && e.Seq > handled(s)
}

// atStart holds before anything was queued.
func atStart(s agent.Situation) bool {
	return len(s.Actions) == 0 && s.Negotiation.State == buyer.Found
}

// quietFor holds when the seller wrote nothing for d since the first action.
func quietFor(d time.Duration) func(agent.Situation) bool {
	return func(s agent.Situation) bool {
		if len(s.Actions) == 0 {
			return false
		}
		last := s.Actions[0].QueuedAt
		if e, ok := lastOf(s, "message_in"); ok {
			last = time.UnixMilli(e.AtMS)
		}
		return s.Now.Sub(last) >= d
	}
}

func listingIs(status agent.ListingStatus) func(agent.Situation) bool {
	return func(s agent.Situation) bool { return s.Listing.Status == status }
}

func state(st buyer.State) func(agent.Situation) bool {
	return func(s agent.Situation) bool { return s.Negotiation.State == st }
}

func all(conds ...func(agent.Situation) bool) func(agent.Situation) bool {
	return func(s agent.Situation) bool {
		for _, c := range conds {
			if !c(s) {
				return false
			}
		}
		return true
	}
}

// The answers.

func say(text, reason string) func(agent.Situation) agent.Decision {
	return func(agent.Situation) agent.Decision {
		return agent.Decision{Step: &buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: text}}, Reason: reason}}
	}
}

func bid(cents int64, reason string) func(agent.Situation) agent.Decision {
	return func(s agent.Situation) agent.Decision {
		next := s.Now.Add(6 * time.Hour)
		return agent.Decision{Step: &buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: cents}}, Reason: reason}, Next: &next}
	}
}

func accept(text string, cents int64) func(agent.Situation) agent.Decision {
	return func(agent.Situation) agent.Decision {
		return agent.Decision{Step: &buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: text}}, To: buyer.Agreed, AgreedCents: cents, Reason: "akkoord"}}
	}
}

// acceptOffer accepts the amount the seller's last message offers.
func acceptOffer(text string) func(agent.Situation) agent.Decision {
	return func(s agent.Situation) agent.Decision {
		e, _ := lastOf(s, "message_in")
		offers := detect.OfferedCents(e.Body)
		if len(offers) == 0 {
			return waitDay(s)
		}
		return accept(text, offers[0])(s)
	}
}

func end(to buyer.State, reason string) func(agent.Situation) agent.Decision {
	return func(agent.Situation) agent.Decision {
		return agent.Decision{Step: &buyer.Step{To: to, Reason: reason}}
	}
}

func ask(kind buyer.QuestionKind, note string, step buyer.Step) func(agent.Situation) agent.Decision {
	return func(s agent.Situation) agent.Decision {
		return agent.Decision{Question: &buyer.Question{Kind: kind, Note: note, Step: step, ExpiresAt: s.Now.Add(24 * time.Hour)}}
	}
}

func message(text string) []buyer.Send { return []buyer.Send{{Kind: buyer.SendMessage, Text: text}} }
