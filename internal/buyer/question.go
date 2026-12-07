package buyer

import (
	"strings"
	"time"
)

// QuestionKind is what a question to the user is about, so Telegram and the
// dashboard can word it in either language.
type QuestionKind string

const (
	AboutPrice    QuestionKind = "price"             // a bid or price outside the limits
	AboutContact  QuestionKind = "contact"           // giving a phone number or an address
	AboutLeaving  QuestionKind = "leave_marktplaats" // the seller wants WhatsApp, Tikkie, a bank transfer, …
	AboutScam     QuestionKind = "scam"              // the scam verdict is above the product's line
	AboutUnclear  QuestionKind = "unclear"           // the agent doesn't understand the seller
	AboutConfirm  QuestionKind = "confirm"           // "ask me everything": any step
	AboutSomeElse QuestionKind = "other"
)

var questionKinds = []QuestionKind{AboutPrice, AboutContact, AboutLeaving, AboutScam, AboutUnclear, AboutConfirm, AboutSomeElse}

// Valid reports whether k is a known kind.
func (k QuestionKind) Valid() bool {
	for _, known := range questionKinds {
		if k == known {
			return true
		}
	}
	return false
}

// Question is what an agent asks the user: what it is about, the step a yes
// applies, and until when it can be answered.
type Question struct {
	Kind QuestionKind
	// SpendsMoney marks a question whose yes spends money (an order, a
	// payment), which #99 doesn't let an agent answer.
	SpendsMoney bool
	// Note is the agent's short text for the user.
	Note      string
	Step      Step
	ExpiresAt time.Time
	// Scam is the scam verdict when it was asked, nil when there was none:
	// a yes to a scam question holds only while it hasn't risen (#132).
	Scam *ScamSeen
}

// ScamSeen is a scam verdict as a question saw it.
type ScamSeen struct {
	Level   string `json:"level"`
	Percent int    `json:"percent"`
}

// Validate checks the question on its own, at now.
func (q Question) Validate(now time.Time) error {
	if !q.Kind.Valid() {
		return invalid("unknown question kind %q", q.Kind)
	}
	if !TextOK(q.Note, MaxNote) {
		return invalid("the note is at most %d characters", MaxNote)
	}
	if !q.ExpiresAt.After(now) || q.ExpiresAt.After(now.Add(MaxWaitOn)) {
		return invalid("a question can be answered from now for at most %s", MaxWaitOn)
	}
	return q.Step.Validate()
}

// Answer is the user's answer to a question.
type Answer string

const (
	Yes      Answer = "yes"      // apply exactly the question's step
	No       Answer = "no"       // don't; the agent thinks again
	Instruct Answer = "instruct" // Zelf antwoorden, as an instruction for the agent
	Write    Answer = "write"    // Zelf antwoorden, as the literal message to send
	Stop     Answer = "stop"     // end the negotiation
)

// Valid reports whether a is a known answer.
func (a Answer) Valid() bool {
	return a == Yes || a == No || a == Instruct || a == Write || a == Stop
}

// HasText reports whether a comes with the user's own words.
func (a Answer) HasText() bool { return a == Instruct || a == Write }

// CheckText reports whether text fits answer a: words for Instruct and Write,
// none for the others.
func (a Answer) CheckText(text string) bool {
	if !a.HasText() {
		return text == ""
	}
	return strings.TrimSpace(text) != "" && TextOK(text, MaxText)
}

// Channel is where an answer came from.
type Channel string

const (
	Dashboard Channel = "dashboard"
	Telegram  Channel = "telegram"
	MCP       Channel = "mcp"
)

// Valid reports whether c is a known channel.
func (c Channel) Valid() bool { return c == Dashboard || c == Telegram || c == MCP }
