package monitor

import (
	"encoding/json"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/store"
)

// The AI buyer's messages in Telegram (#79), in Telegram's HTML mode. Every
// text a seller or the model wrote is escaped and cut short. The words are in
// internal/i18n/texts_buyer_telegram.go.

// Lengths of what a seller or the model wrote, in a message. The messages a
// step sends share actionLength, so a question stays well under Telegram's
// 4096 characters, even with what Ja does in it twice.
const (
	quoteLength   = 300
	titleLength   = 120
	messageLength = 600
	actionLength  = 1500
)

var amsterdam = func() *time.Location {
	if location, err := time.LoadLocation("Europe/Amsterdam"); err == nil {
		return location
	}
	return time.UTC
}()

func clock(t time.Time) string { return t.In(amsterdam).Format("15:04") }

// when is a time of day, with the day before it when that isn't today's
// (Amsterdam time): a question can run for days.
func when(lang i18n.Lang, t, now time.Time) string {
	t = t.In(amsterdam)
	y, m, d := t.Date()
	if ny, nm, nd := now.In(amsterdam).Date(); y == ny && m == nm && d == nd {
		return clock(t)
	}
	return i18n.T(lang, "buyer.tg.day", d, int(m), clock(t))
}

var tags = regexp.MustCompile(`<[^>]*>`)

// visibleLength is how many characters Telegram counts in an HTML message:
// UTF-16 code units, so an emoji counts twice.
func visibleLength(s string) int {
	return len(utf16.Encode([]rune(html.UnescapeString(tags.ReplaceAllString(s, "")))))
}

// cut shortens s to n characters, with an ellipsis.
func cut(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n-1])) + "…"
}

func esc(s string, n int) string { return html.EscapeString(cut(s, n)) }

func bold(s string) string { return "<b>" + s + "</b>" }

// stepAction says in words what a yes does: exactly the stored step, not the
// model's note.
func stepAction(lang i18n.Lang, b []byte) string {
	action, _ := stepActionCut(lang, b)
	return action
}

// stepActionCut is stepAction, and whether a message in it was cut short.
func stepActionCut(lang i18n.Lang, b []byte) (action string, shortened bool) {
	var step buyer.Step
	if json.Unmarshal(b, &step) != nil {
		return i18n.T(lang, "buyer.tg.do.nothing"), false
	}
	parts := []string{}
	messages := 0
	for _, send := range step.Send {
		if send.Kind == buyer.SendMessage {
			messages++
		}
	}
	each := messageLength
	if messages > 0 {
		each = min(messageLength, actionLength/messages)
	}
	for _, send := range step.Send {
		switch send.Kind {
		case buyer.SendBid:
			parts = append(parts, i18n.T(lang, "buyer.tg.do.bid", bold(i18n.Euro(lang, send.AmountCents))))
		case buyer.SendMessage:
			shortened = shortened || utf8.RuneCountInString(strings.TrimSpace(send.Text)) > each
			parts = append(parts, i18n.T(lang, "buyer.tg.do.message", "<i>“"+esc(send.Text, each)+"”</i>"))
		case buyer.SendWithdrawBid:
			parts = append(parts, i18n.T(lang, "buyer.tg.do.withdraw"))
		}
	}
	if p := step.Pickup; p != nil {
		parts = append(parts, i18n.T(lang, "buyer.tg.do.pickup", bold(day(lang, p.At)), esc(p.Place, buyer.MaxPickupPlace)))
	}
	switch step.To {
	case "":
	case buyer.Agreed:
		parts = append(parts, i18n.T(lang, "buyer.tg.do.agree", bold(i18n.Euro(lang, step.AgreedCents))))
	case buyer.Lost:
		parts = append(parts, i18n.T(lang, "buyer.tg.do.lost"))
	case buyer.Stopped:
		parts = append(parts, i18n.T(lang, "buyer.tg.do.stopped"))
	case buyer.Done:
		parts = append(parts, i18n.T(lang, "buyer.tg.do.done"))
	default:
		if key := "buyer.tg.to." + string(step.To); i18n.Has(key) {
			parts = append(parts, i18n.T(lang, "buyer.tg.do.state", i18n.T(lang, key)))
		}
	}
	if len(parts) == 0 {
		return i18n.T(lang, "buyer.tg.do.nothing"), false
	}
	return strings.Join(parts, " · "), shortened
}

// questionHTML is a question's message, followed by what happened to it
// (state: the wanted state of the sender, see BuyerQuestionsToUpdate). It
// always fits in a message.
func questionHTML(lang i18n.Lang, v db.QuestionViewRow, state string, now time.Time) string {
	text := questionText(lang, v, state, now, true)
	if visibleLength(text) > notify.MaxMessage {
		text = questionText(lang, v, state, now, false)
	}
	return text
}

// questionText is questionHTML, with what Ja does again in the line of an
// answered yes when repeat is set.
func questionText(lang i18n.Lang, v db.QuestionViewRow, state string, now time.Time, repeat bool) string {
	var b strings.Builder
	if v.DryRun {
		b.WriteString(bold(i18n.T(lang, "buyer.tg.dry_run")) + " · ")
	}
	b.WriteString(bold(esc(v.Title, titleLength)))
	prices := []string{}
	if v.AskingCents != nil {
		prices = append(prices, i18n.T(lang, "buyer.tg.asking", i18n.Euro(lang, *v.AskingCents)))
	}
	if rules, err := config.ReadBuyRules(v.Rules); err == nil && rules.Price.MaxCents != nil {
		prices = append(prices, i18n.T(lang, "buyer.tg.max", i18n.Euro(lang, *rules.Price.MaxCents)))
	}
	if len(prices) > 0 {
		b.WriteString("\n" + strings.Join(prices, " · "))
	}
	if strings.TrimSpace(v.SellerSaid) != "" {
		b.WriteString("\n\n" + i18n.T(lang, "buyer.tg.seller", "<i>“"+esc(v.SellerSaid, quoteLength)+"”</i>"))
	} else if v.SellerBidCents != nil {
		b.WriteString("\n\n" + i18n.T(lang, "buyer.tg.seller_bid", i18n.Euro(lang, *v.SellerBidCents)))
	}
	action, shortened := stepActionCut(lang, v.Step)
	b.WriteString("\n\n" + i18n.T(lang, "buyer.tg.yes_does", bold(i18n.T(lang, "buyer.tg.btn.yes")), action))
	if shortened {
		// Ja would send the whole text, which this message doesn't show: no
		// Ja here (#93), only on the dashboard.
		b.WriteString("\n<i>" + i18n.T(lang, "buyer.tg.cut") + "</i>")
	}
	if state == "open" || state == "waiting" {
		b.WriteString("\n" + i18n.T(lang, "buyer.tg.until", when(lang, v.ExpiresAt, now)))
	}
	if !repeat {
		action = ""
	}
	if line := questionState(lang, v, state, action, now); line != "" {
		b.WriteString("\n\n" + line)
	}
	return b.String()
}

// questionState is the line under a question that closed, or "".
func questionState(lang i18n.Lang, v db.QuestionViewRow, state, action string, now time.Time) string {
	switch {
	case state == "open":
		return ""
	case state == "waiting":
		return bold(i18n.T(lang, "buyer.tg.shown.waiting"))
	case state == "expired":
		return bold(i18n.T(lang, "buyer.tg.shown.expired", when(lang, v.ExpiresAt, now)))
	case state == "superseded":
		return bold(i18n.T(lang, "buyer.tg.shown.superseded"))
	case state == "paused":
		return bold(i18n.T(lang, "buyer.tg.shown.paused"))
	case strings.HasPrefix(state, "answered:"):
		return answeredLine(lang, v, action, now)
	}
	return bold(i18n.T(lang, "buyer.tg.shown.cancelled"))
}

// answerWord is an answer in a few words, with where it came from when that
// wasn't this chat.
func answerWord(lang i18n.Lang, answer, via string) string {
	word := i18n.T(lang, "buyer.tg.answer.own")
	switch buyer.Answer(answer) {
	case buyer.Yes:
		word = i18n.T(lang, "buyer.tg.answer.yes")
	case buyer.No:
		word = i18n.T(lang, "buyer.tg.answer.no")
	case buyer.Stop:
		word = i18n.T(lang, "buyer.tg.answer.stop")
	}
	switch buyer.Channel(via) {
	case buyer.Dashboard:
		word += " · " + i18n.T(lang, "buyer.tg.via.dashboard")
	case buyer.MCP:
		word += " · " + i18n.T(lang, "buyer.tg.via.mcp")
	}
	return word
}

func answeredLine(lang i18n.Lang, v db.QuestionViewRow, action string, now time.Time) string {
	word := bold(answerWord(lang, valueOr(v.Answer), valueOr(v.AnsweredVia)))
	detail := ""
	switch {
	case buyer.Answer(valueOr(v.Answer)) == buyer.Yes:
		detail = action
	case v.AnswerText != "":
		detail = "<i>“" + esc(v.AnswerText, quoteLength) + "”</i>"
	}
	if v.ClosedAt != nil {
		detail = strings.TrimPrefix(strings.Join([]string{detail, when(lang, *v.ClosedAt, now)}, " · "), " · ")
	}
	if detail == "" {
		return word
	}
	return i18n.T(lang, "buyer.tg.shown.answered", word, detail)
}

func valueOr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// questionButtons are the buttons under an open question. A step whose text
// the message cut short gets no Ja: the user says yes only to what they read.
func questionButtons(lang i18n.Lang, approval string, cut bool) [][]notify.Button {
	first := []notify.Button{{Text: i18n.T(lang, "buyer.tg.btn.no"), Data: notify.QuestionData(approval, 'n')}}
	if !cut {
		first = append([]notify.Button{{Text: i18n.T(lang, "buyer.tg.btn.yes"), Data: notify.QuestionData(approval, 'y')}}, first...)
	}
	return [][]notify.Button{
		first,
		{{Text: i18n.T(lang, "buyer.tg.btn.own"), Data: notify.QuestionData(approval, 'o')}, {Text: i18n.T(lang, "buyer.tg.btn.pause"), Data: notify.QuestionData(approval, 'p')}},
	}
}

// cutStep reports whether the question's message cuts a text of its step.
func cutStep(lang i18n.Lang, step []byte) bool {
	_, cut := stepActionCut(lang, step)
	return cut
}

// eventLine is one notice in a few words, or "" for an event that isn't one.
// agreed is the negotiation's price, for an agreement stored without one.
func eventLine(lang i18n.Lang, e db.NegotiationEvent, agreed *int64) string {
	euro := func(c *int64) string {
		if c == nil {
			return ""
		}
		return i18n.Euro(lang, *c)
	}
	switch e.Kind {
	case "bid_out":
		return i18n.T(lang, "buyer.tg.ev.bid_out", euro(e.AmountCents))
	case "bid_in":
		return i18n.T(lang, "buyer.tg.ev.bid_in", euro(e.AmountCents))
	case "message_out":
		return i18n.T(lang, "buyer.tg.ev.message_out")
	case "idle":
		return i18n.T(lang, "buyer.tg.ev.idle", int(store.NegotiationIdle/(24*time.Hour)))
	case "pickup":
		var data struct {
			AtMS int64 `json:"at_ms"`
		}
		if json.Unmarshal(e.Data, &data) != nil || data.AtMS == 0 {
			return ""
		}
		return i18n.T(lang, "buyer.tg.ev.pickup", day(lang, time.UnixMilli(data.AtMS)))
	case "pickup_cleared":
		if e.Actor == "app" {
			return i18n.T(lang, "buyer.tg.ev.pickup_unconfirmed")
		}
		return i18n.T(lang, "buyer.tg.ev.pickup_cleared")
	case "pickup_reminder", "pickup_check", "pickup_failed":
		return i18n.T(lang, "buyer.tg.ev."+e.Kind)
	case "state":
		to := valueOr(e.StateTo)
		switch {
		case to == string(buyer.Agreed):
			if e.AmountCents != nil {
				agreed = e.AmountCents
			}
			return i18n.T(lang, "buyer.tg.ev.agreed", euro(agreed))
		case to == string(buyer.PickupPlanned):
			// The pickup event says when.
			return ""
		case to == string(buyer.Stopped) && e.Reason == store.ReasonIdle:
			return i18n.T(lang, "buyer.tg.ev.stopped_idle", int(store.NegotiationIdle/(24*time.Hour)))
		case to == string(buyer.Stopped) && e.Reason == store.ReasonDryRunIdle:
			return i18n.T(lang, "buyer.tg.ev.stopped_dry_run")
		case to == string(buyer.Stopped) && e.Reason == store.ReasonIdleLong:
			return i18n.T(lang, "buyer.tg.ev.stopped_idle", int(store.NegotiationIdleLong/(24*time.Hour)))
		case to != "":
			return i18n.T(lang, "buyer.tg.ev."+to)
		}
	}
	return ""
}

// attention reports whether an event gets a message of its own besides the
// status message, so the user gets a push: an idle notice, the pickup and its
// reminder and "Gelukt?", and the end.
func attention(e db.NegotiationEvent) bool {
	switch e.Kind {
	case "idle", "pickup", "pickup_reminder", "pickup_check":
		return true
	}
	to := buyer.State(valueOr(e.StateTo))
	// A proefrit that ran out ends quietly: its status message says so.
	return e.Kind == "state" && to.Final() && e.Reason != store.ReasonDryRunIdle
}

// statusLines is how many events the status message lists, the newest.
const statusLines = 8

// statusHTML is a negotiation's status message: the listing and its last
// events, one per line.
func statusHTML(lang i18n.Lang, n db.StatusViewRow, events []db.NegotiationEvent, unsent []db.BuyerAction, now time.Time) string {
	var b strings.Builder
	if n.DryRun {
		// As drawn: "Proefrit · <title>", and that nothing is sent.
		b.WriteString(bold(i18n.T(lang, "buyer.tg.dry_run")) + " · " + esc(n.Title, titleLength) + "\n" + i18n.T(lang, "buyer.tg.dry_run_note") + "\n")
	} else {
		b.WriteString(bold(esc(n.Title, titleLength)))
		if n.AskingCents != nil {
			b.WriteString(" · " + i18n.Euro(lang, *n.AskingCents))
		}
		b.WriteString("\n")
	}
	if buyer.State(n.State) == buyer.PickupPlanned {
		if p := pickupHTML(lang, n); p != "" {
			b.WriteString("\n" + p + "\n")
		}
	}
	type line struct {
		at   time.Time
		text string
	}
	lines := []line{}
	// Both come newest first: read backwards, so what one step did at the
	// same moment keeps its own order in the stable sort.
	for _, e := range slices.Backward(events) {
		if text := eventLine(lang, e, n.AgreedCents); text != "" {
			lines = append(lines, line{e.At, text})
		}
	}
	for _, a := range slices.Backward(unsent) {
		lines = append(lines, line{a.CreatedAt, unsentLine(lang, a)})
	}
	slices.SortStableFunc(lines, func(x, y line) int { return x.at.Compare(y.at) })
	if len(lines) > statusLines {
		lines = lines[len(lines)-statusLines:]
	}
	for _, l := range lines {
		b.WriteString("\n" + when(lang, l.at, now) + " " + l.text)
	}
	return b.String()
}

// unsentLine is what a dry run would have sent (#79).
func unsentLine(lang i18n.Lang, a db.BuyerAction) string {
	switch {
	case a.Kind == string(buyer.SendWithdrawBid):
		return i18n.T(lang, "buyer.tg.dry.withdraw")
	case a.Kind == string(buyer.SendBid) && a.AmountCents != nil:
		return i18n.T(lang, "buyer.tg.dry.bid", i18n.Euro(lang, *a.AmountCents))
	}
	return i18n.T(lang, "buyer.tg.dry.message", "<i>“"+esc(a.Body, quoteLength)+"”</i>")
}

// noticeHTML is the message of its own for an event that needs attention; a
// pickup's has the appointment.
func noticeHTML(lang i18n.Lang, n db.StatusViewRow, e db.NegotiationEvent) string {
	text := bold(esc(n.Title, titleLength)) + "\n" + eventLine(lang, e, n.AgreedCents)
	switch e.Kind {
	case "pickup", "pickup_reminder", "pickup_check":
		if p := pickupHTML(lang, n); p != "" {
			text += "\n\n" + p
		}
	}
	return text
}

// day is a day and time, Amsterdam time.
func day(lang i18n.Lang, t time.Time) string {
	t = t.In(amsterdam)
	_, m, d := t.Date()
	return i18n.T(lang, "buyer.tg.day", d, int(m), clock(t))
}

// pickupHTML is the planned pickup (#81): when, where and with whom, and a
// map link for the place, or "" without one. The place and name are the
// seller's words, escaped; they are blanked a while after the pickup.
func pickupHTML(lang i18n.Lang, n db.StatusViewRow) string {
	if n.PickupAt == nil {
		return ""
	}
	text := i18n.T(lang, "buyer.tg.pickup.at", day(lang, *n.PickupAt))
	if n.PickupPlace != "" {
		link := buyer.PickupMapURL + url.QueryEscape(n.PickupPlace)
		text += "\n" + esc(n.PickupPlace, buyer.MaxPickupPlace) +
			` · <a href="` + html.EscapeString(link) + `">` + i18n.T(lang, "buyer.tg.pickup.map") + "</a>"
	}
	if n.PickupSellerName != "" {
		text += "\n" + i18n.T(lang, "buyer.tg.pickup.seller", esc(n.PickupSellerName, buyer.MaxPickupName))
	}
	return text
}

// pickupButtons are the buttons under a reminder (Lukt, Lukt niet) and a
// "Gelukt?" (Gelukt, Niet gelukt); none under other notices.
func pickupButtons(lang i18n.Lang, e db.NegotiationEvent) [][]notify.Button {
	button := func(key string, k byte) notify.Button {
		return notify.Button{Text: i18n.T(lang, "buyer.tg.btn."+key), Data: notify.PickupData(e.NegotiationID, e.Seq, k)}
	}
	switch e.Kind {
	case "pickup_reminder":
		return [][]notify.Button{{button("pickup_ok", 'k'), button("pickup_cant", 'c')}}
	case "pickup_check":
		return [][]notify.Button{{button("pickup_done", 'd'), button("pickup_failed", 'f')}}
	}
	return nil
}

// neutralHTML replaces a message whose negotiation's texts were blanked or
// that was deleted: the product's name (the user's own words) when it is still
// known, and nothing of the seller.
func neutralHTML(lang i18n.Lang, product string) string {
	if product == "" {
		return i18n.T(lang, "buyer.tg.shown.neutral")
	}
	return bold(esc(product, titleLength)) + "\n" + i18n.T(lang, "buyer.tg.shown.neutral")
}
