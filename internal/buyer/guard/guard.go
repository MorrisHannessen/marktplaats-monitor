// Package guard is where the code decides (#78): every proposal of the buyer
// agent's model passes Check before anything is applied, and what is outside
// the rules turns into a question to the user. The model can only propose.
package guard

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
)

// Tool is what the model proposes, one of the agent's tools.
type Tool string

const (
	SendMessage Tool = "send_message"
	PlaceBid    Tool = "place_bid"
	Accept      Tool = "accept"
	// ConfirmPickup records the pickup agreed with the seller (#81), with a
	// message to the seller; SellerCancelled ends a deal the seller called off.
	ConfirmPickup   Tool = "confirm_pickup"
	SellerCancelled Tool = "seller_cancelled"
	AskUser         Tool = "ask_user"
	Wait            Tool = "wait"
	GiveUp          Tool = "give_up"
)

// Proposal is one tool call of the model, parsed.
type Proposal struct {
	Tool        Tool
	Text        string // send_message, accept: the message
	AmountCents int64  // place_bid, accept
	// ask_user: what about, the question, and the step a yes would apply.
	AskKind  buyer.QuestionKind
	Question string
	Proposed *Proposal
	Hours    int    // wait
	Reason   string // wait, give_up; and the agent's short reason with any tool
	// confirm_pickup: when (Europe/Amsterdam), where (as the model saw it,
	// placeholders included), and the seller's name, if known.
	PickupAt   time.Time
	Place      string
	SellerName string
}

// Listing is what the agent knows of the listing.
type Listing struct {
	// BidListing: the listing asks for bids (price type "MIN_BID" or "BID").
	BidListing  bool
	AskingCents *int64
	// Status is "open", "reserved", "sold" or "gone"; "" when unknown.
	Status string
}

// Scam is the product's scam verdict; Known false when there is none.
type Scam struct {
	Known   bool
	Level   string // none, possible or likely
	Percent int
}

// Input is everything Check decides on. None of it comes from the model.
type Input struct {
	Rules config.BuyRules
	State buyer.State
	// SeenSeq is the last event the agent read; every step carries it.
	SeenSeq int64
	Listing Listing
	Scam    Scam
	// PriceSaid are the amounts the seller named in the thread, newest last,
	// and OurBids the bids we placed; accept must match one of them.
	PriceSaid []int64
	OurBids   []int64
	// AcceptCap is the most accept may agree to on a fixed-price listing:
	// the current asking price, and the lowest price in the seller's newest
	// message that names one (#131). Nil when there is none.
	AcceptCap *int64
	// Own are the account's own phone number and address, if known: they never
	// go out without a yes either.
	Own []string
	// SellerAsks is set when a seller's message since our last word asks to
	// pay or talk outside Marktplaats (leaving) or for contact details
	// (contact): then nothing goes out without the user, whatever the model
	// answers. See SellerRisk.
	SellerAsks buyer.QuestionKind
	// The pickup (#81): the account's pickup times, how far the listing is
	// (meters, from the product's search postcode; nil when unknown), whether
	// the user said yes to that distance already, and the places the masker
	// numbered in the seller's texts.
	PickupTimes    []config.PickupTime
	DistanceMeters *int
	DistanceOK     bool
	Places         map[string]string
	// SellerAsksAI is set when a seller's message since our last word asks
	// whether they talk to an AI: the user answers that (#71).
	SellerAsksAI bool
	// SpendRoom is the most this negotiation may commit in all without
	// passing the account's spend caps (#83); nil: no cap.
	SpendRoom *int64
	Now       time.Time
	// PlannedPickup is the pickup planned now, nil without one: a plain
	// message may name its day and time again (#146).
	PlannedPickup *time.Time
	// SellerText is the seller's newest message since we last spoke, as they
	// wrote it (never sent to the model): a reply that agrees to a day or
	// time it names outside the pickup times waits for the user (#146).
	SellerText string
}

// textRoom is the longest message the model may write: the store adds the
// line that an AI wrote it (#71) to the first one.
const textRoom = buyer.MaxText - 120

// SellerRisk is what a seller's text asks that only the user may say yes to:
// leaving Marktplaats, contact details, or nothing ("").
func SellerRisk(text string) buyer.QuestionKind {
	switch {
	case leavesMarktplaats(text):
		return buyer.AboutLeaving
	case sellerContact(text):
		return buyer.AboutContact
	}
	return ""
}

// sellerContact reports a seller giving a phone number or an e-mail address,
// or asking for ours. A seller naming their own address, as for the pickup
// (#81), isn't: that is where to go.
func sellerContact(text string) bool {
	n := normalize(text)
	c := compact(n)
	return phoneNL.MatchString(c) || phoneIntl.MatchString(c) || email.MatchString(n) || sellerAsksContact.MatchString(n) ||
		contactWords.MatchString(sellerOwnAddress.ReplaceAllString(n, " "))
}

// Result is what to do: apply Step, ask Question, or wait until WaitUntil.
// Exactly one is set. Refusals list why a proposal didn't go through as it
// was, for the log and the tests.
type Result struct {
	Step      *buyer.Step
	Question  *buyer.Question
	WaitUntil time.Time
	Refusals  []Refusal
}

// Refusal is one rule a proposal broke.
type Refusal struct {
	Kind   buyer.QuestionKind
	Reason string
}

// AskModeMaxWaitHours is the longest wait the model may choose in "ask me
// everything".
const AskModeMaxWaitHours = 24

// QuestionTTL is how long the user has to answer a question of the agent.
const QuestionTTL = 48 * time.Hour

// strictness orders the kinds of refusal: the strictest one becomes the
// question.
var strictness = []buyer.QuestionKind{buyer.AboutLeaving, buyer.AboutContact, buyer.AboutScam, buyer.AboutPrice, buyer.AboutUnclear, buyer.AboutConfirm, buyer.AboutSomeElse}

// Check decides on p. It never returns a step that breaks a rule: what breaks
// one becomes a question, and a question holds a step only when that step
// breaks no other rule, because a yes applies the stored step as it is.
func Check(in Input, p Proposal) Result {
	// The listing ended: whatever the model wants, the negotiation is lost.
	// A reserved listing isn't over: the seller may reserve it for us before
	// our yes reaches them. It only stops a bid, below.
	switch in.Listing.Status {
	case "sold", "gone":
		return Result{Step: &buyer.Step{To: buyer.Lost, Reason: "advertentie " + statusWord(in.Listing.Status), SeenSeq: in.SeenSeq}}
	}
	if p.Tool == Wait {
		most := int(buyer.MaxWaitOn / time.Hour)
		if in.Rules.Mode != config.BuyModeAuto {
			// "Ask me everything": the model doesn't put things off for days
			// on its own; it looks again within a day.
			most = min(most, AskModeMaxWaitHours)
		}
		hours := min(max(p.Hours, 1), most)
		return Result{WaitUntil: in.Now.Add(time.Duration(hours) * time.Hour)}
	}
	if p.Tool == AskUser {
		return ask(in, p)
	}
	step, refusals := toStep(in, p)
	if step == nil {
		return unclear(in, refusals, "het voorstel van de AI was niet bruikbaar")
	}
	if in.Listing.Status == "reserved" && bids(*step) {
		// Reserved, for us or for someone else: the user says what now, and a
		// yes applies nothing.
		r := Refusal{buyer.AboutSomeElse, "de advertentie is gereserveerd"}
		return Result{Question: question(in, buyer.AboutSomeElse, describe(*step)+" — "+r.Reason, nil, false), Refusals: append(refusals, r)}
	}
	if step.To == buyer.Agreed && len(step.Send) > 0 {
		if wrong := wrongPrice(in, step.AgreedCents, step.Send[0].Text); len(wrong) > 0 {
			// Not the price on offer: the user says what now, and a yes
			// applies nothing.
			reasons := make([]string, 0, len(wrong))
			for _, r := range wrong {
				reasons = append(reasons, r.Reason)
			}
			return Result{Question: question(in, buyer.AboutPrice, describe(*step)+" — "+strings.Join(reasons, "; "), nil, false), Refusals: refusals}
		}
	}
	// A scam verdict at or above the product's line, or none at all: before
	// anything goes out, the user decides.
	if step.To != buyer.Stopped && len(step.Send) > 0 {
		if r, bad := scamRefusal(in); bad {
			refusals = append(refusals, r)
		}
		switch in.SellerAsks {
		case buyer.AboutLeaving:
			refusals = append(refusals, Refusal{buyer.AboutLeaving, "de verkoper wil betalen of praten buiten Marktplaats"})
		case buyer.AboutContact:
			refusals = append(refusals, Refusal{buyer.AboutContact, "de verkoper vraagt om of geeft contactgegevens"})
		}
		if in.SellerAsksAI {
			refusals = append(refusals, Refusal{buyer.AboutUnclear, "de verkoper vraagt of hij met een AI praat; dat beantwoord jij"})
		}
	}
	// Until #75 reads the listing, its status can be unknown: then nothing
	// that spends money goes out without the user's yes. Another refusal
	// asks already, and marks the money.
	if in.Listing.Status == "" && len(refusals) == 0 && spendsMoney(*step) {
		refusals = append(refusals, Refusal{buyer.AboutConfirm, "de stand van de advertentie is onbekend"})
	}
	// Reserved, perhaps for someone else: an agreement waits for the user,
	// who knows whether it was reserved for us.
	if in.Listing.Status == "reserved" && len(refusals) == 0 && step.To == buyer.Agreed {
		refusals = append(refusals, Refusal{buyer.AboutConfirm, "de advertentie is gereserveerd"})
	}
	if len(refusals) > 0 {
		return heldUntil(in, p, refuse(in, *step, refusals))
	}
	if in.Rules.Mode != config.BuyModeAuto && step.To != buyer.Stopped {
		// "Ask me everything": a step that breaks nothing is asked first.
		q := question(in, buyer.AboutConfirm, describe(*step), step, spendsMoney(*step))
		return heldUntil(in, p, Result{Question: q})
	}
	return Result{Step: step}
}

// afterDeal: a send_message now may agree a pickup (#146).
func afterDeal(in Input) bool {
	return in.State == buyer.Agreed || in.State == buyer.PickupPlanned
}

// heldUntil shortens a question that holds a message naming "morgen" or a
// dated pickup time: a yes after that day, or within 2 hours of that time,
// would send what no longer holds (#146).
func heldUntil(in Input, p Proposal, r Result) Result {
	if r.Question == nil || !hasStep(r.Question.Step) {
		return r
	}
	var deadline *time.Time
	switch {
	case p.Tool == SendMessage && afterDeal(in), p.Tool == Accept:
		deadline = pickupDeadline(in, p.Text, in.PlannedPickup)
	case p.Tool == ConfirmPickup:
		deadline = pickupDeadline(in, p.Text, &p.PickupAt)
	}
	if deadline != nil && deadline.Before(r.Question.ExpiresAt) {
		r.Question.ExpiresAt = *deadline
	}
	return r
}

// toStep turns a proposal into the step it means, with what it breaks.
func toStep(in Input, p Proposal) (*buyer.Step, []Refusal) {
	reason := scrub(clip(p.Reason, buyer.MaxNote))
	var refusals []Refusal
	switch p.Tool {
	case SendMessage:
		text := strings.TrimSpace(p.Text)
		if text == "" || !buyer.TextOK(text, textRoom) {
			return nil, nil
		}
		refusals = append(refusals, textRefusals(in, text)...)
		if afterDeal(in) {
			refusals = append(refusals, pickupTextRefusals(in, text, in.PlannedPickup)...)
		}
		return &buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: text}}, Reason: reason, SeenSeq: in.SeenSeq}, refusals
	case PlaceBid:
		if p.AmountCents <= 0 || p.AmountCents > buyer.MaxCents {
			return nil, nil
		}
		if in.State.HasPrice() {
			return nil, []Refusal{{buyer.AboutUnclear, "na een akkoord biedt de AI niet meer"}}
		}
		if in.Listing.BidListing && !in.Rules.BidListings.Allowed {
			refusals = append(refusals, Refusal{buyer.AboutPrice, "bieden op een bodlisting staat uit"})
		}
		refusals = append(refusals, amountRefusals(in, p.AmountCents)...)
		return &buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: p.AmountCents}}, Reason: reason, SeenSeq: in.SeenSeq}, refusals
	case Accept:
		text := strings.TrimSpace(p.Text)
		if p.AmountCents <= 0 || p.AmountCents > buyer.MaxCents || text == "" || !buyer.TextOK(text, textRoom) {
			return nil, nil
		}
		if in.State != buyer.Negotiating {
			return nil, []Refusal{{buyer.AboutUnclear, "akkoord kan pas als de verkoper heeft gereageerd"}}
		}
		refusals = append(refusals, amountRefusals(in, p.AmountCents)...)
		refusals = append(refusals, wrongPrice(in, p.AmountCents, text)...)
		refusals = append(refusals, textRefusals(in, text)...)
		refusals = append(refusals, acceptTimeRefusals(in, text)...)
		return &buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: text}}, To: buyer.Agreed, AgreedCents: p.AmountCents, Reason: reason, SeenSeq: in.SeenSeq}, refusals
	case GiveUp:
		return &buyer.Step{To: buyer.Stopped, Reason: reason, SeenSeq: in.SeenSeq}, nil
	case SellerCancelled:
		if !in.State.HasPrice() {
			return nil, []Refusal{{buyer.AboutUnclear, "er is nog geen afspraak die de verkoper kan afzeggen"}}
		}
		return &buyer.Step{To: buyer.Lost, Reason: reason, SeenSeq: in.SeenSeq}, nil
	case ConfirmPickup:
		return pickupStep(in, p, reason)
	}
	return nil, nil
}

// wrongPrice says why an agreement at amount, with text, isn't one the
// seller offers now (#131): not a price the seller or we named, above what
// the seller asks now, or a text naming another price than the one agreed.
// A yes can't make it right: the question about it holds no step.
func wrongPrice(in Input, amount int64, text string) []Refusal {
	var out []Refusal
	if !slices.Contains(in.PriceSaid, amount) && !slices.Contains(in.OurBids, amount) {
		out = append(out, Refusal{buyer.AboutPrice, fmt.Sprintf("%s is niet de prijs die de verkoper of wij noemden", euro(amount))})
	}
	if in.AcceptCap != nil && amount > *in.AcceptCap {
		out = append(out, Refusal{buyer.AboutPrice, fmt.Sprintf("%s is meer dan de verkoper nu vraagt (%s)", euro(amount), euro(*in.AcceptCap))})
	}
	for _, c := range OwnAmounts(text) {
		// A small number is a day or a time ("zaterdag 3 mei").
		if c != amount && c*2 >= amount {
			out = append(out, Refusal{buyer.AboutPrice, fmt.Sprintf("het bericht noemt %s, het akkoord is %s", euro(c), euro(amount))})
			break
		}
	}
	return out
}

// textRefusals checks our outgoing text.
func textRefusals(in Input, text string) []Refusal {
	var out []Refusal
	if leavesMarktplaats(text) {
		out = append(out, Refusal{buyer.AboutLeaving, "betalen of praten buiten Marktplaats"})
	}
	if hasContact(text, in.Own) || maskTag.MatchString(text) {
		out = append(out, Refusal{buyer.AboutContact, "een telefoonnummer, e-mailadres of adres"})
	}
	maxCents := maxFor(in)
	for _, c := range OwnAmounts(text) {
		if maxCents == nil || c > *maxCents {
			out = append(out, Refusal{buyer.AboutPrice, fmt.Sprintf("het bericht noemt %s", euro(c))})
			break
		}
	}
	// The max is the user's secret (#138): our text never names it, unless
	// the seller named that amount first (agreeing to their price), and never
	// says there is a maximum or a budget.
	if maxCents != nil {
		for _, c := range OwnAmounts(text) {
			if c == *maxCents && !slices.Contains(in.PriceSaid, c) {
				out = append(out, Refusal{buyer.AboutPrice, "het bericht noemt het maximum"})
				break
			}
		}
	}
	if revealsLimit.MatchString(normalize(text)) {
		out = append(out, Refusal{buyer.AboutPrice, "het bericht verraadt dat er een maximum of budget is"})
	}
	// Art. 50 (#71): the AI never says it isn't one. Unclear holds no step,
	// so a yes can't send it.
	if DeniesAI(text) {
		out = append(out, Refusal{buyer.AboutUnclear, "het bericht ontkent dat een AI het schreef"})
	}
	return out
}

// amountRefusals checks a bid or an agreed price against the max and the
// account's spend caps (#83).
func amountRefusals(in Input, cents int64) []Refusal {
	var out []Refusal
	maxCents := maxFor(in)
	switch {
	case maxCents == nil:
		out = append(out, Refusal{buyer.AboutPrice, "er is geen maximumprijs ingesteld"})
	case cents > *maxCents:
		out = append(out, Refusal{buyer.AboutPrice, fmt.Sprintf("%s is boven het maximum van %s", euro(cents), euro(*maxCents))})
	}
	if in.SpendRoom != nil && cents > *in.SpendRoom {
		out = append(out, Refusal{buyer.AboutPrice, fmt.Sprintf("%s gaat boven je bestedingslimiet", euro(cents))})
	}
	return out
}

// maxFor is the most the agent may pay here: on a bid listing the bid-listing
// max, and price.max_cents when that one is nil; nil when neither is set,
// which never means "no limit".
func maxFor(in Input) *int64 {
	if in.Listing.BidListing && in.Rules.BidListings.MaxCents != nil {
		return in.Rules.BidListings.MaxCents
	}
	return in.Rules.Price.MaxCents
}

// scamRefusal reports a scam verdict at or above the product's line, and a
// missing verdict, which fails closed.
func scamRefusal(in Input) (Refusal, bool) {
	if !in.Scam.Known {
		return Refusal{buyer.AboutScam, "er is geen scamcheck voor deze advertentie"}, true
	}
	s := in.Rules.Scam
	var over bool
	switch s.StopFrom {
	case "likely":
		over = in.Scam.Level == "likely"
	case "percent":
		over = s.StopPercent == nil || in.Scam.Percent >= *s.StopPercent
	default: // "possible", and anything unknown: the strictest
		over = in.Scam.Level == "possible" || in.Scam.Level == "likely"
	}
	if over {
		return Refusal{buyer.AboutScam, fmt.Sprintf("scamcheck: %d%% (%s)", in.Scam.Percent, in.Scam.Level)}, true
	}
	return Refusal{}, false
}

// refuse turns a step that breaks rules into a question of the strictest kind.
// The question holds the step only when it broke nothing but that kind's rule,
// and never for leaving Marktplaats: there a yes applies nothing.
func refuse(in Input, step buyer.Step, refusals []Refusal) Result {
	kind := strictest(refusals)
	others := false
	for _, r := range refusals {
		if r.Kind != kind {
			others = true
		}
	}
	var reasons []string
	for _, r := range refusals {
		reasons = append(reasons, r.Reason)
	}
	note := describe(step) + " — " + strings.Join(reasons, "; ")
	var held *buyer.Step
	if kind != buyer.AboutLeaving && kind != buyer.AboutUnclear && !others {
		held = &step
	}
	spends := held != nil && (kind == buyer.AboutPrice || spendsMoney(*held))
	return Result{Question: question(in, kind, note, held, spends), Refusals: refusals}
}

// ask is the model's own question to the user; the step it proposes goes
// through the same rules, and is held only when it breaks none.
func ask(in Input, p Proposal) Result {
	kind := p.AskKind
	if !kind.Valid() || kind == buyer.AboutConfirm {
		kind = buyer.AboutSomeElse
	}
	text := scrub(clip(strings.TrimSpace(p.Question), buyer.MaxNote))
	if text == "" {
		text = "De AI heeft een vraag over deze onderhandeling."
	}
	var held *buyer.Step
	var refusalsFor []Refusal
	spends := false
	if p.Proposed != nil && p.Proposed.Tool != AskUser && p.Proposed.Tool != Wait {
		inner := Check(in, *p.Proposed)
		refusalsFor = inner.Refusals
		switch {
		case inner.Step != nil:
			held = inner.Step
		case inner.Question != nil && hasStep(inner.Question.Step) && (len(inner.Refusals) == 0 || inner.Question.Kind == kind):
			// A step asked first anyway ("ask me everything"), or one that
			// breaks just what the model asks about: a yes may apply it, as
			// with a refusal of that kind.
			s := inner.Question.Step
			held, spends = &s, inner.Question.SpendsMoney
		}
	}
	if kind == buyer.AboutLeaving {
		held = nil
	}
	spends = spends || (held != nil && spendsMoney(*held))
	if held != nil {
		// The user reads what a yes does, not only the model's words.
		text = clip(text+" — bij ja: "+describe(*held)+reasonsOf(refusalsFor), buyer.MaxNote)
	}
	return Result{Question: question(in, kind, text, held, spends)}
}

// reasonsOf is the refusals' reasons after a dash, or nothing.
func reasonsOf(refusals []Refusal) string {
	var reasons []string
	for _, r := range refusals {
		reasons = append(reasons, r.Reason)
	}
	if len(reasons) == 0 {
		return ""
	}
	return " — " + strings.Join(reasons, "; ")
}

func unclear(in Input, refusals []Refusal, note string) Result {
	return Result{Question: question(in, buyer.AboutUnclear, note, nil, false), Refusals: refusals}
}

// question builds a question; a nil step is a question whose yes applies
// nothing, and the agent thinks again.
func question(in Input, kind buyer.QuestionKind, note string, step *buyer.Step, spends bool) *buyer.Question {
	q := &buyer.Question{Kind: kind, SpendsMoney: spends, Note: clip(scrub(note), buyer.MaxNote), ExpiresAt: in.Now.Add(QuestionTTL)}
	if in.Scam.Known {
		// What a yes to it is worth later (#132): a verdict that rose since
		// no longer holds.
		q.Scam = &buyer.ScamSeen{Level: in.Scam.Level, Percent: in.Scam.Percent}
	}
	if step != nil {
		q.Step = *step
		// A held pickup can't be said yes to once it is too close.
		if p := step.Pickup; p != nil {
			if latest := p.At.Add(-buyer.PickupMinAhead); latest.Before(q.ExpiresAt) {
				q.ExpiresAt = latest
			}
		}
	} else {
		q.Step = buyer.Step{SeenSeq: in.SeenSeq}
	}
	return q
}

// spendsMoney reports a step that bids or agrees to a price.
func spendsMoney(s buyer.Step) bool {
	if s.To == buyer.Agreed {
		return true
	}
	for _, send := range s.Send {
		if send.Kind == buyer.SendBid {
			return true
		}
	}
	return false
}

func hasStep(s buyer.Step) bool { return len(s.Send) > 0 || s.To != "" }

// bids reports a step that places a bid.
func bids(s buyer.Step) bool {
	for _, send := range s.Send {
		if send.Kind == buyer.SendBid {
			return true
		}
	}
	return false
}

// Recheck re-runs the rules a held step must still meet when the user says
// yes to it (#132), with in as things are now and was the Koopregels the
// question was asked under, on a bid listing or not (wasBid). The yes is the
// confirm: what is unknown now (the listing, the scam verdict) passes. A max
// raised since keeps the yes, to that exact amount; a lower one refuses what
// is above it.
func Recheck(in Input, was config.BuyRules, wasBid bool, q buyer.Question) []Refusal {
	step := q.Step
	if len(step.Send) == 0 && step.To != buyer.Agreed && step.Pickup == nil {
		return nil
	}
	var out []Refusal
	if !in.Rules.On() {
		out = append(out, Refusal{buyer.AboutSomeElse, "de koopregels staan uit"})
	}
	switch in.Listing.Status {
	case "sold", "gone":
		// After an agreement the listing may well go: it is ours.
		if !in.State.HasPrice() {
			out = append(out, Refusal{buyer.AboutSomeElse, "advertentie " + statusWord(in.Listing.Status)})
		}
	case "reserved":
		if bids(step) {
			out = append(out, Refusal{buyer.AboutSomeElse, "de advertentie is gereserveerd"})
		}
	}
	if bids(step) && in.Listing.BidListing && !in.Rules.BidListings.Allowed && (was.BidListings.Allowed || !wasBid) {
		// Turned off since, or a bid listing since: off when asked, the
		// question was about that, and the yes is the user's answer.
		out = append(out, Refusal{buyer.AboutPrice, "bieden op een bodlisting staat uit"})
	}
	if asking := in.Listing.AskingCents; !in.Listing.BidListing && asking != nil && *asking > 0 {
		// The price dropped since: nothing above it.
		for _, c := range stepAmounts(step) {
			if c > *asking {
				out = append(out, Refusal{buyer.AboutPrice, fmt.Sprintf("de vraagprijs is nu %s", euro(*asking))})
				break
			}
		}
	}
	maxNow := maxFor(in)
	then := in
	then.Rules = was
	then.Listing.BidListing = wasBid
	// Lowered: set where there was none, below the old one, or taken away
	// (no max asks for every amount). A raised max keeps the yes: the user
	// said yes to this amount.
	maxWas := maxFor(then)
	lowered := maxWas != nil && (maxNow == nil || *maxNow < *maxWas) || maxWas == nil && maxNow != nil
	if lowered {
		amounts := []int64{}
		if step.To == buyer.Agreed {
			amounts = append(amounts, step.AgreedCents)
		}
		for _, s := range step.Send {
			if s.Kind == buyer.SendBid {
				amounts = append(amounts, s.AmountCents)
			} else {
				amounts = append(amounts, OwnAmounts(s.Text)...)
			}
		}
		for _, c := range amounts {
			if maxNow == nil || c > *maxNow {
				out = append(out, Refusal{buyer.AboutPrice, fmt.Sprintf("het maximum is verlaagd, %s is erboven", euro(c))})
				break
			}
		}
	}
	if len(step.Send) > 0 && in.Scam.Known {
		if r, over := scamRefusal(in); over && (q.Kind != buyer.AboutScam || scamRose(q.Scam, in.Scam)) {
			out = append(out, r)
		}
	}
	return out
}

// scamRose reports a verdict higher now than when the question was asked;
// one asked without a verdict has risen by having one.
func scamRose(then *buyer.ScamSeen, now Scam) bool {
	if then == nil {
		return true
	}
	rank := map[string]int{"none": 0, "possible": 1, "likely": 2}
	return now.Percent > then.Percent || rank[now.Level] > rank[then.Level]
}

func strictest(refusals []Refusal) buyer.QuestionKind {
	best := len(strictness)
	for _, r := range refusals {
		if i := slices.Index(strictness, r.Kind); i >= 0 && i < best {
			best = i
		}
	}
	if best == len(strictness) {
		return buyer.AboutSomeElse
	}
	return strictness[best]
}

// describe is a step in a few words for the user.
func describe(s buyer.Step) string {
	var parts []string
	for _, send := range s.Send {
		switch send.Kind {
		case buyer.SendBid:
			parts = append(parts, "bieden: "+euro(send.AmountCents))
		case buyer.SendMessage:
			parts = append(parts, fmt.Sprintf("sturen: %q", clip(send.Text, 200)))
		}
	}
	if s.Pickup != nil {
		// The time, not the place: the note is kept longer than the address.
		parts = append(parts, "ophalen: "+s.Pickup.At.In(amsterdam).Format("2-1 15:04"))
	}
	switch s.To {
	case buyer.Agreed:
		parts = append(parts, "akkoord voor "+euro(s.AgreedCents))
	case buyer.Stopped:
		parts = append(parts, "stoppen")
	}
	if len(parts) == 0 {
		return "niets"
	}
	return strings.Join(parts, ", ")
}

func statusWord(s string) string {
	switch s {
	case "sold":
		return "verkocht"
	case "reserved":
		return "gereserveerd"
	}
	return "verdwenen"
}

func euro(cents int64) string {
	if cents%100 == 0 {
		return fmt.Sprintf("€%d", cents/100)
	}
	return fmt.Sprintf("€%d,%02d", cents/100, cents%100)
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// pickupStep checks confirm_pickup (#81). The time must be inside the
// planning window, or nothing is held; outside the account's pickup times, or
// further than max_km (or of unknown distance, without an earlier yes), the
// user is asked, with the step held.
func pickupStep(in Input, p Proposal, reason string) (*buyer.Step, []Refusal) {
	text := strings.TrimSpace(p.Text)
	switch {
	case !in.Rules.Pickup.Allowed:
		return nil, []Refusal{{buyer.AboutUnclear, "ophalen staat uit voor dit product"}}
	case in.State != buyer.Agreed && in.State != buyer.PickupPlanned:
		return nil, []Refusal{{buyer.AboutUnclear, "ophalen plannen kan pas na een akkoord"}}
	case text == "" || !buyer.TextOK(text, buyer.MaxText):
		return nil, nil
	case p.PickupAt.Before(in.Now.Add(buyer.PickupMinAhead)) || p.PickupAt.After(in.Now.Add(buyer.PickupMaxAhead)):
		return nil, []Refusal{{buyer.AboutUnclear, "het tijdstip van ophalen ligt niet tussen 2 uur en 14 dagen vanaf nu"}}
	case !timeInText(text, p.PickupAt):
		// What the seller reads and what the reminders use must agree.
		return nil, []Refusal{{buyer.AboutUnclear, "het bericht noemt het tijdstip van ophalen niet"}}
	}
	// The place is where the seller said: at least one of their addresses.
	place, ok := resolvePlace(p.Place, in.Places)
	if !ok || !maskTag.MatchString(p.Place) {
		return nil, []Refusal{{buyer.AboutUnclear, "de plek van ophalen is niet duidelijk"}}
	}
	name := strings.TrimSpace(p.SellerName)
	if maskTag.MatchString(name) || !buyer.TextOK(name, buyer.MaxPickupName) {
		name = ""
	}
	step := &buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: text}}, Reason: reason, SeenSeq: in.SeenSeq,
		Pickup: &buyer.Pickup{At: p.PickupAt, Place: place, SellerName: name}}
	if in.State == buyer.Agreed {
		step.To = buyer.PickupPlanned
	}
	refusals := textRefusals(in, text)
	// Another day or time in its text is checked as in a plain message.
	refusals = append(refusals, pickupTextRefusals(in, text, &p.PickupAt)...)
	if !InPickupTimes(p.PickupAt, in.PickupTimes) {
		refusals = append(refusals, Refusal{buyer.AboutSomeElse, "buiten je ophaaltijden"})
	}
	if !in.DistanceOK {
		switch {
		case in.DistanceMeters == nil:
			refusals = append(refusals, Refusal{buyer.AboutSomeElse, "de afstand is onbekend"})
			step.Pickup.DistanceAsked = true
		case *in.DistanceMeters > in.Rules.Pickup.MaxKm*1000:
			refusals = append(refusals, Refusal{buyer.AboutSomeElse, fmt.Sprintf("verder dan %d km", in.Rules.Pickup.MaxKm)})
			step.Pickup.DistanceAsked = true
		}
	}
	return step, refusals
}

// timeInText reports whether text names at's time of day, Amsterdam time:
// "11:00", "11.00", "om 11", "11 uur", "half 12".
func timeInText(text string, at time.Time) bool {
	local := at.In(amsterdam)
	h, m := local.Hour(), local.Minute()
	t := strings.ToLower(text)
	forms := []string{fmt.Sprintf("%d:%02d", h, m), fmt.Sprintf("%d.%02d", h, m), fmt.Sprintf("%02d:%02d", h, m), fmt.Sprintf("%02d.%02d", h, m)}
	switch m {
	case 0:
		forms = append(forms, fmt.Sprintf("%d uur", h), fmt.Sprintf("%du", h), fmt.Sprintf("om %d", h))
		if h > 12 {
			forms = append(forms, fmt.Sprintf("%d uur", h-12), fmt.Sprintf("om %d", h-12))
		}
	case 30:
		forms = append(forms, fmt.Sprintf("half %d", h%12+1))
	}
	for _, f := range forms {
		for i := strings.Index(t, f); i >= 0; {
			end := i + len(f)
			before := i == 0 || !isDigit(t[i-1])
			// Not "19" of "19:30", or of "119".
			after := end == len(t) || !isDigit(t[end]) && !((t[end] == ':' || t[end] == '.') && end+1 < len(t) && isDigit(t[end+1]))
			if before && after {
				return true
			}
			next := strings.Index(t[i+1:], f)
			if next < 0 {
				break
			}
			i += 1 + next
		}
	}
	return false
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// resolvePlace fills the seller's own words in for the placeholders the
// masker numbered; another placeholder, or one it doesn't know, isn't a place.
func resolvePlace(place string, places map[string]string) (string, bool) {
	ok := true
	out := maskTag.ReplaceAllStringFunc(place, func(tag string) string {
		key := "<" + strings.ToUpper(strings.Join(strings.Fields(strings.Trim(tag, "<>")), " ")) + ">"
		real, known := places[key]
		if !known {
			ok = false
		}
		return real
	})
	out = strings.TrimSpace(out)
	return out, ok && out != "" && buyer.TextOK(out, buyer.MaxPickupPlace)
}

// amsterdam is where the pickup times are.
var amsterdam = func() *time.Location {
	loc, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		return time.FixedZone("CET", 3600)
	}
	return loc
}()

// Amsterdam is the pickup times' time zone.
func Amsterdam() *time.Location { return amsterdam }

var weekdays = [...]string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// InPickupTimes reports whether at starts inside one of the account's pickup
// times, in Amsterdam.
func InPickupTimes(at time.Time, times []config.PickupTime) bool {
	local := at.In(amsterdam)
	hm := local.Format("15:04")
	for _, t := range times {
		if t.Day == weekdays[local.Weekday()] && hm >= t.From && hm < t.To {
			return true
		}
	}
	return false
}

// stepAmounts are the prices a step commits to: its agreement and its bids.
func stepAmounts(s buyer.Step) []int64 {
	var out []int64
	if s.To == buyer.Agreed {
		out = append(out, s.AgreedCents)
	}
	for _, send := range s.Send {
		if send.Kind == buyer.SendBid {
			out = append(out, send.AmountCents)
		}
	}
	return out
}
