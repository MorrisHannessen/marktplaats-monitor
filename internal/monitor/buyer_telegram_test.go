package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/store"
	"marktplaats-monitor/internal/testkit"
)

// The AI buyer's questions in Telegram (#79), against a fake Bot API that
// keeps the messages, so edits and presses can be followed.

type tgMessage struct {
	ID      int64
	Chat    string
	Text    string
	Buttons [][]notify.Button
	// ForceReply: the message asks the app to reply to it.
	ForceReply bool
}

type buyerBot struct {
	*httptest.Server
	mu       sync.Mutex
	next     int64
	updates  []string
	messages map[int64]*tgMessage
	order    []int64 // message IDs in the order they were sent
	edits    int
	toasts   []string
	// status makes sends and edits to a chat fail with it; editStatus only
	// its edits.
	status     map[string]int
	editStatus map[string]int
	sendStatus map[string]int
	// calls are the methods called, in order.
	calls []string
	// gone are messages the user deleted: edits fail.
	gone map[int64]bool
}

func newBuyerBot(t *testing.T) *buyerBot {
	t.Helper()
	b := &buyerBot{next: 100, messages: map[int64]*tgMessage{}, status: map[string]int{}, editStatus: map[string]int{}, sendStatus: map[string]int{}, gone: map[int64]bool{}}
	b.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.Header().Set("Content-Type", "application/json")
		chat, _ := payload["chat_id"].(string)
		b.calls = append(b.calls, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
		if status := b.status[chat]; status != 0 && !strings.HasSuffix(r.URL.Path, "/getUpdates") && !strings.HasSuffix(r.URL.Path, "/getMe") {
			w.WriteHeader(status)
			io.WriteString(w, telegramRefusal(status))
			return
		}
		buttons := func() [][]notify.Button {
			markup, _ := payload["reply_markup"].(map[string]any)
			raw, _ := json.Marshal(markup["inline_keyboard"])
			var rows [][]notify.Button
			_ = json.Unmarshal(raw, &rows)
			return rows
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			io.WriteString(w, `{"ok":true,"result":{"id":99,"is_bot":true,"username":"TestBot"}}`)
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			answer := "[]"
			if len(b.updates) > 0 {
				answer, b.updates = b.updates[0], b.updates[1:]
			}
			fmt.Fprintf(w, `{"ok":true,"result":%s}`, answer)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			if status := b.sendStatus[chat]; status != 0 {
				w.WriteHeader(status)
				io.WriteString(w, telegramRefusal(status))
				return
			}
			b.next++
			text, _ := payload["text"].(string)
			markup, _ := payload["reply_markup"].(map[string]any)
			m := &tgMessage{ID: b.next, Chat: chat, Text: text, Buttons: buttons(), ForceReply: markup["force_reply"] == true}
			b.messages[m.ID] = m
			b.order = append(b.order, m.ID)
			fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d}}`, m.ID)
		case strings.HasSuffix(r.URL.Path, "/editMessageReplyMarkup"):
			id := int64(payload["message_id"].(float64))
			m, ok := b.messages[id]
			if !ok || b.gone[id] {
				w.WriteHeader(400)
				io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: message to edit not found"}`)
				return
			}
			m.Buttons = buttons()
			io.WriteString(w, `{"ok":true,"result":true}`)
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			if status := b.editStatus[chat]; status != 0 {
				w.WriteHeader(status)
				io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: MESSAGE_TOO_LONG"}`)
				return
			}
			id := int64(payload["message_id"].(float64))
			m, ok := b.messages[id]
			if !ok || b.gone[id] {
				w.WriteHeader(400)
				io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: message to edit not found"}`)
				return
			}
			text, _ := payload["text"].(string)
			rows := buttons()
			if m.Text == text && len(m.Buttons) == len(rows) {
				w.WriteHeader(400)
				io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: message is not modified"}`)
				return
			}
			m.Text, m.Buttons = text, rows
			b.edits++
			io.WriteString(w, `{"ok":true,"result":true}`)
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			text, _ := payload["text"].(string)
			b.toasts = append(b.toasts, text)
			io.WriteString(w, `{"ok":true,"result":true}`)
		default:
			t.Error("unexpected call", r.URL.Path)
		}
	}))
	t.Cleanup(b.Close)
	return b
}

func (b *buyerBot) queue(update string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.updates = append(b.updates, "["+update+"]")
}

// last is the newest message, or nil.
func (b *buyerBot) last() *tgMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.order) == 0 {
		return nil
	}
	m := *b.messages[b.order[len(b.order)-1]]
	return &m
}

func (b *buyerBot) message(id int64) tgMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	return *b.messages[id]
}

// sentTo is the messages sent to chat, oldest first.
func (b *buyerBot) sentTo(chat string) []tgMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []tgMessage{}
	for _, id := range b.order {
		if m := b.messages[id]; m.Chat == chat {
			out = append(out, *m)
		}
	}
	return out
}

// called is the methods called since the last look.
func (b *buyerBot) called() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	calls := b.calls
	b.calls = nil
	return calls
}

func (b *buyerBot) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.order)
}

func (b *buyerBot) toast() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.toasts) == 0 {
		return "<none>"
	}
	t := b.toasts[len(b.toasts)-1]
	b.toasts = nil
	return t
}

func pressUpdate(id, chat, from, message int64, data string) string {
	return fmt.Sprintf(`{"update_id":%d,"callback_query":{"id":"cb%d","from":{"id":%d,"language_code":"nl"},"message":{"message_id":%d,"chat":{"id":%d,"type":"private"}},"data":%q}}`,
		id, id, from, message, chat, data)
}

func textUpdate(id, chat int64, text string, replyTo int64) string {
	reply := ""
	if replyTo != 0 {
		reply = fmt.Sprintf(`,"reply_to_message":{"message_id":%d}`, replyTo)
	}
	return fmt.Sprintf(`{"update_id":%d,"message":{"message_id":%d,"text":%q,"chat":{"id":%d,"type":"private","first_name":"Sam"},"from":{"id":%d,"language_code":"nl"}%s}}`,
		id, id+1000, text, chat, chat, reply)
}

// buyerChat is the test admin with a linked chat, a product, the bot, the
// Sender and the update loop, on one clock.
type buyerChat struct {
	t       *testing.T
	s       *store.Store
	admin   string
	watch   string
	chat    int64
	bot     *buyerBot
	sender  *Sender
	updates *TelegramUpdates
	clock   *time.Time
	next    int64
}

func newBuyerChat(t *testing.T) *buyerChat {
	t.Helper()
	m := testManager(t)
	s := m.Store
	setBotToken(t, s, "123:FAKE_TOKEN")
	bot := newBuyerBot(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	c := &buyerChat{t: t, s: s, admin: testkit.Admin(t, s.DB), watch: s.WatchID, chat: 555, bot: bot, clock: &now, next: 1}
	clock := func() time.Time { return *c.clock }
	pacer := &Pacer{Now: clock, Sleep: noSleep}
	c.sender = &Sender{Store: s, Pacer: pacer, TelegramBase: bot.URL, Now: clock, Sleep: noSleep}
	c.updates = &TelegramUpdates{Store: s, Pacer: pacer, TelegramBase: bot.URL, Now: clock, PollTimeout: time.Second}
	// Linked before anything happened.
	execSQL(t, s, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, $2, 'Sam', $3)`, c.admin, c.chat, now.Add(-time.Hour))
	return c
}

func (c *buyerChat) send() {
	c.t.Helper()
	if err := c.sender.SendDue(c.t.Context()); err != nil {
		c.t.Fatal(err)
	}
}

func (c *buyerChat) poll(update string) {
	c.t.Helper()
	c.bot.queue(update)
	if err := c.updates.Poll(c.t.Context()); err != nil {
		c.t.Fatal(err)
	}
}

func (c *buyerChat) press(message int64, data string) string {
	c.t.Helper()
	c.next++
	c.poll(pressUpdate(c.next, c.chat, c.chat, message, data))
	return c.bot.toast()
}

// listed records item as the product saw it, on sale now, and makes rules
// the product's Koopregels: a yes is checked against both (#132).
func (c *buyerChat) listed(item string, rules config.BuyRules) {
	c.t.Helper()
	mustRecord(c.t, c.s, []marktplaats.Product{sample(item, 30000)}, manualTestConfig(), *c.clock)
	view, err := c.s.BuyRules(c.t.Context(), c.watch, c.admin)
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err := c.s.SaveBuyRules(c.t.Context(), c.watch, c.admin, rules, view.Revision); err != nil {
		c.t.Fatal(err)
	}
	c.quiet()
}

// quiet drops the notices the test's own setup wrote (#83: a change of the
// Koopregels is told in Telegram), so a test sees only what it looks at.
func (c *buyerChat) quiet() {
	c.t.Helper()
	execSQL(c.t, c.s, `DELETE FROM buyer_notices WHERE user_id = $1 AND kind = 'rules'`, c.admin)
}

// ask starts a negotiation on item and asks to bid 270 euros, with a note
// that says something else: the message shows the step.
func (c *buyerChat) ask(item string, expires time.Duration) store.Approval {
	c.t.Helper()
	return c.askWith(item, expires, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: 27000}}})
}

// askWith is ask, with step as the question's step.
func (c *buyerChat) askWith(item string, expires time.Duration, step buyer.Step) store.Approval {
	c.t.Helper()
	ctx := c.t.Context()
	rules := config.DefaultBuyRules()
	rules.Mode = config.BuyModeAsk
	rules.Price.MaxCents = ptr(int64(26000))
	c.listed(item, rules)
	id, _, err := c.s.StartNegotiation(ctx, store.NewNegotiation{Account: c.admin, WatchID: c.watch, ItemID: item, Title: "PS5 Slim disc <2 controllers>",
		URL: "https://www.marktplaats.nl/v/" + item, AskingCents: ptr(int64(30000)), PriceType: "FIXED", Rules: rules}, *c.clock)
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err := c.s.RecordIncoming(ctx, id, store.Incoming{Kind: buyer.SendMessage, Text: "Voor €280 is hij van jou. <b>Bel 06-1</b>", ExternalID: "in-" + item}, *c.clock); err != nil {
		c.t.Fatal(err)
	}
	// Only this one is due, so the claim takes it.
	execSQL(c.t, c.s, `UPDATE negotiations SET wake_at = CASE WHEN id = $1 THEN $2::timestamptz END WHERE finished_at IS NULL`, id, *c.clock)
	claim, err := c.s.ClaimNegotiation(ctx, "agent", *c.clock, time.Hour)
	if err != nil || claim.ID != id {
		c.t.Fatalf("claim %+v %v", claim, err)
	}
	step.SeenSeq = claim.EventSeq
	a, err := c.s.Ask(ctx, id, claim.ClaimID, buyer.Question{Kind: buyer.AboutPrice, Note: "Bied €300",
		Step: step, ExpiresAt: c.clock.Add(expires)}, *c.clock)
	if err != nil {
		c.t.Fatal(err)
	}
	if err := c.s.ReleaseNegotiation(ctx, id, claim.ClaimID, nil, *c.clock); err != nil {
		c.t.Fatal(err)
	}
	return a
}

func (c *buyerChat) status(approval string) string {
	c.t.Helper()
	var status string
	if err := c.s.DB.QueryRow(c.t.Context(), `SELECT status FROM approvals WHERE id = $1`, approval).Scan(&status); err != nil {
		c.t.Fatal(err)
	}
	return status
}

func TestAQuestionInTelegram(t *testing.T) {
	c := newBuyerChat(t)
	a := c.ask("m1", time.Hour)
	// Two web copies, one after the other: the question goes out once.
	c.send()
	c.send()
	if c.bot.count() != 1 {
		t.Fatalf("%d messages, want 1", c.bot.count())
	}
	q := *c.bot.last()
	euro := i18n.Euro(i18n.NL, 27000)
	for _, want := range []string{"<b>PS5 Slim disc &lt;2 controllers&gt;</b>", "Vraagprijs " + i18n.Euro(i18n.NL, 30000), "jouw max " + i18n.Euro(i18n.NL, 26000),
		"&lt;b&gt;Bel 06-1&lt;/b&gt;", "<b>Ja</b> = bieden: <b>" + euro + "</b>", "Antwoord vóór"} {
		if !strings.Contains(q.Text, want) {
			t.Errorf("no %q in %q", want, q.Text)
		}
	}
	// What Ja does comes from the stored step, not the AI's note.
	if strings.Contains(q.Text, "300,") || strings.Contains(q.Text, "Bied") {
		t.Errorf("the note shows: %q", q.Text)
	}
	if len(q.Buttons) != 2 || q.Buttons[0][0].Text != "Ja" || q.Buttons[0][0].Data != "q:"+a.ID+":y" || q.Buttons[1][1].Text != "Pauzeer" || q.Buttons[1][1].Data != "q:"+a.ID+":p" {
		t.Fatalf("buttons %+v", q.Buttons)
	}

	if toast := c.press(q.ID, "q:"+a.ID+":y"); toast != "Ja: bieden: "+euro {
		t.Fatalf("toast %q", toast)
	}
	if c.status(a.ID) != "answered" {
		t.Fatal("the press didn't answer")
	}
	var via, from string
	if err := c.s.DB.QueryRow(t.Context(), `SELECT answered_via, answered_from FROM approvals WHERE id = $1`, a.ID).Scan(&via, &from); err != nil || via != "telegram" || from != "chat:555" {
		t.Fatalf("answered via %q from %q, %v", via, from, err)
	}
	// Nothing goes to Marktplaats: the yes queued the step's bid, no more.
	if n := countBuyerActions(t, c.s); n != 1 {
		t.Fatalf("%d actions queued", n)
	}
	c.send()
	if got := c.bot.message(q.ID); len(got.Buttons) != 0 || !strings.Contains(got.Text, "<b>Ja</b> · bieden: <b>"+euro+"</b>") {
		t.Fatalf("after the answer: %+v", got)
	}
	// A second press changes nothing and says what counted.
	if toast := c.press(q.ID, "q:"+a.ID+":n"); toast != "Al beantwoord: Ja" {
		t.Fatalf("second press: %q", toast)
	}
	if n := countBuyerActions(t, c.s); n != 1 {
		t.Fatalf("%d actions after the second press", n)
	}
}

func countBuyerActions(t *testing.T, s *store.Store) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM buyer_actions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A press from another chat, by someone else, or on a question of another
// account does nothing.
func TestPressesThatDontCount(t *testing.T) {
	c := newBuyerChat(t)
	a := c.ask("m1", time.Hour)
	c.send()
	q := *c.bot.last()
	// A chat that isn't linked.
	c.poll(pressUpdate(20, 777, 777, q.ID, "q:"+a.ID+":y"))
	if toast := c.bot.toast(); toast != "Deze vraag hoort niet bij dit account" {
		t.Fatalf("an unlinked chat: %q", toast)
	}
	// Another admin's linked chat.
	other, err := c.s.CreateAccount("ander@voorbeeld.nl", "long enough password", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	buyerAdmin(t, c.s, other)
	execSQL(t, c.s, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, 888, 'Kim', now())`, other)
	c.poll(pressUpdate(21, 888, 888, q.ID, "q:"+a.ID+":y"))
	if toast := c.bot.toast(); toast != "Deze vraag hoort niet bij dit account" {
		t.Fatalf("another account's chat: %q", toast)
	}
	// Someone else than the chat's person, and data that isn't ours: an
	// empty answer, so the app stops spinning.
	c.poll(pressUpdate(22, c.chat, 999, q.ID, "q:"+a.ID+":y"))
	if toast := c.bot.toast(); toast != "" {
		t.Fatalf("someone else: %q", toast)
	}
	c.poll(pressUpdate(23, c.chat, c.chat, q.ID, "x:"+a.ID+":y"))
	if toast := c.bot.toast(); toast != "" {
		t.Fatalf("data that isn't ours: %q", toast)
	}
	// A demoted admin.
	execSQL(t, c.s, `UPDATE users SET role = 'user' WHERE id = $1`, c.admin)
	if toast := c.press(q.ID, "q:"+a.ID+":y"); toast != "Dit account kan de AI-koper niet gebruiken" {
		t.Fatalf("a demoted admin: %q", toast)
	}
	if c.status(a.ID) != "open" {
		t.Fatal("a press that doesn't count answered")
	}
}

// A question whose text Telegram cuts short has no Ja (#93): Ja would send
// what the user didn't read. A Ja pressed anyway doesn't count.
func TestNoYesToACutText(t *testing.T) {
	c := newBuyerChat(t)
	long := strings.Repeat("Ik haal hem zaterdag op. ", 28)
	a := c.askWith("m9", time.Hour, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: long}}})
	c.send()
	q := *c.bot.last()
	if !strings.Contains(q.Text, "hier geen Ja: kies Nee of Zelf antwoorden") {
		t.Fatalf("the message doesn't say where to say yes: %s", q.Text)
	}
	for _, row := range q.Buttons {
		for _, b := range row {
			if strings.HasSuffix(b.Data, ":y") {
				t.Fatalf("a cut text has a Ja button: %+v", q.Buttons)
			}
		}
	}
	if toast := c.press(q.ID, "q:"+a.ID+":y"); toast != "Te lang voor een Ja in Telegram: kies Nee of Zelf antwoorden." {
		t.Fatalf("a Ja on a cut text: %q", toast)
	}
	if c.status(a.ID) != "open" {
		t.Fatal("a Ja on a cut text answered")
	}
	// Nee still works.
	c.press(q.ID, "q:"+a.ID+":n")
	if c.status(a.ID) != "answered" {
		t.Fatal("Nee on a cut text didn't answer")
	}
}

// An expired question can't be answered, and its message says so.
func TestAnExpiredQuestionInTelegram(t *testing.T) {
	c := newBuyerChat(t)
	a := c.ask("m1", time.Hour)
	c.send()
	q := *c.bot.last()
	*c.clock = c.clock.Add(time.Hour + time.Minute)
	if toast := c.press(q.ID, "q:"+a.ID+":y"); toast != "Deze vraag is verlopen" {
		t.Fatalf("toast %q", toast)
	}
	c.send()
	if got := c.bot.message(q.ID); len(got.Buttons) != 0 || !strings.Contains(got.Text, "<b>Verlopen om ") {
		t.Fatalf("after expiry: %+v", got)
	}
}

// The first answer counts on every channel: answered on the dashboard, the
// Telegram message says so, and a press shows that answer.
func TestAnsweredOnTheDashboard(t *testing.T) {
	c := newBuyerChat(t)
	a := c.ask("m1", time.Hour)
	c.send()
	q := *c.bot.last()
	if _, err := c.s.AnswerApproval(t.Context(), store.AnswerInput{ApprovalID: a.ID, Account: c.admin, Answer: buyer.No, Via: buyer.Dashboard}, *c.clock); err != nil {
		t.Fatal(err)
	}
	if toast := c.press(q.ID, "q:"+a.ID+":y"); toast != "Al beantwoord: Nee · via het dashboard" {
		t.Fatalf("toast %q", toast)
	}
	c.send()
	if got := c.bot.message(q.ID); len(got.Buttons) != 0 || !strings.Contains(got.Text, "<b>Nee · via het dashboard</b>") {
		t.Fatalf("after the dashboard: %+v", got)
	}
}

// Zelf antwoorden: the prompt, the reply as an instruction, a photo, a command.
func TestAnswerMyself(t *testing.T) {
	c := newBuyerChat(t)
	a := c.ask("m1", time.Hour)
	c.send()
	q := *c.bot.last()
	c.bot.called()
	if toast := c.press(q.ID, "q:"+a.ID+":o"); toast != "Typ je antwoord" {
		t.Fatalf("toast %q", toast)
	}
	if calls := strings.Join(c.bot.called(), ","); !strings.Contains(calls, "answerCallbackQuery,sendMessage") {
		t.Fatalf("the prompt came before the toast: %s", calls)
	}
	prompt := *c.bot.last()
	if !prompt.ForceReply || prompt.Text != "Wat moet de AI doen?" {
		t.Fatalf("prompt %+v", prompt)
	}
	c.send()
	if got := c.bot.message(q.ID); len(got.Buttons) != 2 || !strings.Contains(got.Text, "wacht op je tekst") {
		t.Fatalf("while waiting: %+v", got)
	}
	// A photo (no text) doesn't answer.
	c.next++
	c.poll(textUpdate(c.next, c.chat, "", 0))
	if got := c.bot.last(); got.Text != "Stuur je antwoord als tekst." || c.status(a.ID) != "open" {
		t.Fatalf("a photo: %+v", got)
	}
	c.next++
	c.poll(textUpdate(c.next, c.chat, "bied 265, niet hoger", prompt.ID))
	if got := c.bot.last(); got.Text != "Instructie doorgegeven aan de AI." {
		t.Fatalf("after the answer: %+v", got)
	}
	var answer, text string
	if err := c.s.DB.QueryRow(t.Context(), `SELECT answer, answer_text FROM approvals WHERE id = $1`, a.ID).Scan(&answer, &text); err != nil || answer != "instruct" || text != "bied 265, niet hoger" {
		t.Fatalf("answered %q %q %v", answer, text, err)
	}
	// Later plain messages are just messages again.
	c.next++
	c.poll(textUpdate(c.next, c.chat, "hallo", 0))
	if got := c.bot.last(); !strings.Contains(got.Text, "Ik stuur alleen meldingen.") {
		t.Fatalf("afterwards: %+v", got)
	}

	// A command cancels a pending answer.
	b := c.ask("m2", time.Hour)
	c.send()
	q2 := *c.bot.last()
	c.press(q2.ID, "q:"+b.ID+":o")
	c.next++
	c.poll(textUpdate(c.next, c.chat, "/help", 0))
	c.next++
	c.poll(textUpdate(c.next, c.chat, "bied 1", 0))
	if c.status(b.ID) != "open" {
		t.Fatal("a command didn't cancel the pending answer")
	}

	// Ja while waiting answers, and the next message is just a message.
	c.press(q2.ID, "q:"+b.ID+":o")
	c.press(q2.ID, "q:"+b.ID+":y")
	*c.clock = c.clock.Add(time.Minute) // past the gap between two short replies
	c.next++
	c.poll(textUpdate(c.next, c.chat, "bied 1", 0))
	if got := c.bot.last(); !strings.Contains(got.Text, "Ik stuur alleen meldingen.") {
		t.Fatalf("a message after Ja: %+v", got)
	}

	// Answered on the dashboard while the chat typed: the words answer
	// nothing, the chat hears so, and the update is confirmed.
	d := c.ask("m3", time.Hour)
	c.send()
	c.press(c.bot.last().ID, "q:"+d.ID+":o")
	if _, err := c.s.AnswerApproval(t.Context(), store.AnswerInput{ApprovalID: d.ID, Account: c.admin, Answer: buyer.No,
		Via: buyer.Dashboard}, *c.clock); err != nil {
		t.Fatal(err)
	}
	c.next++
	c.poll(textUpdate(c.next, c.chat, "max 250", 0))
	if got := c.bot.last(); got.Text != "Deze vraag geldt niet meer." {
		t.Fatalf("answered elsewhere: %+v", got)
	}
	if state, err := c.s.Queries.TelegramUpdateState(t.Context()); err != nil || state.TelegramUpdateOffset != c.next+1 {
		t.Fatalf("offset %d, %v", state.TelegramUpdateOffset, err)
	}

	// Words over the limit are refused, and the question still waits for them.
	e := c.ask("m4", time.Hour)
	c.send()
	c.press(c.bot.last().ID, "q:"+e.ID+":o")
	c.next++
	c.poll(textUpdate(c.next, c.chat, strings.Repeat("a", buyer.MaxText+1), 0))
	if got := c.bot.last(); !strings.HasPrefix(got.Text, "Je antwoord is te lang") || c.status(e.ID) != "open" {
		t.Fatalf("too long: %+v", got)
	}
	// The question closes while the chat types: its words go nowhere.
	if _, err := c.s.AnswerApproval(t.Context(), store.AnswerInput{ApprovalID: e.ID, Account: c.admin, Answer: buyer.No, Via: buyer.Dashboard}, *c.clock); err != nil {
		t.Fatal(err)
	}
	c.next++
	c.poll(textUpdate(c.next, c.chat, "bied 2", 0))
	if got := c.bot.last(); got.Text != "Deze vraag geldt niet meer." {
		t.Fatalf("closed while typing: %+v", got)
	}
}

// Pauzeer pauses the negotiation; /stop pauses all of them for an account
// with the buyer, and keeps the link; /ontkoppel unlinks.
func TestPauseAndStop(t *testing.T) {
	c := newBuyerChat(t)
	a := c.ask("m1", time.Hour)
	c.ask("m2", time.Hour)
	c.send()
	if toast := c.press(c.bot.message(101).ID, "q:"+a.ID+":p"); toast != "Gepauzeerd" {
		t.Fatalf("toast %q", toast)
	}
	// Pauzeer on it again (or the press read again after a crash) counts as
	// done.
	if toast := c.press(c.bot.message(101).ID, "q:"+a.ID+":p"); toast != "Gepauzeerd" {
		t.Fatalf("toast on a closed question %q", toast)
	}
	c.send()
	if got := c.bot.message(101); !strings.Contains(got.Text, "<b>Gepauzeerd · verder via het dashboard</b>") {
		t.Fatalf("after the pause: %+v", got)
	}
	c.next++
	c.poll(textUpdate(c.next, c.chat, "/stop", 0))
	if got := c.bot.last(); !strings.HasPrefix(got.Text, "AI-koper gestopt: 1 onderhandeling staat op pauze") || !strings.Contains(got.Text, "/ontkoppel") {
		t.Fatalf("/stop: %+v", got)
	}
	var open, paused int
	if err := c.s.DB.QueryRow(t.Context(), `SELECT count(*), count(paused_at) FROM negotiations WHERE finished_at IS NULL`).Scan(&open, &paused); err != nil || open != 2 || paused != 2 {
		t.Fatalf("open %d, paused %d, %v", open, paused, err)
	}
	if _, linked, err := c.s.ChatAccount(t.Context(), c.chat); err != nil || !linked {
		t.Fatal("/stop unlinked an account with the buyer")
	}
	// /hervat lifts the stop: what the stop paused goes on, not the one the
	// user paused by hand.
	c.next++
	c.poll(textUpdate(c.next, c.chat, "/hervat", 0))
	if got := c.bot.last(); !strings.HasPrefix(got.Text, "De AI-koper gaat weer verder") && !strings.HasPrefix(got.Text, "Je stop is opgeheven") {
		t.Fatalf("/hervat: %+v", got)
	}
	if st, err := c.s.BuyerStatus(t.Context(), c.admin, *c.clock); err != nil || st.Stopped {
		t.Fatalf("after /hervat: %+v, %v", st, err)
	}
	if countRows(t, c.s, `SELECT count(*) FROM negotiations WHERE id = $1 AND paused_at IS NOT NULL`, a.NegotiationID) != 1 {
		t.Fatal("/hervat resumed a negotiation the user paused")
	}
	c.next++
	c.poll(textUpdate(c.next, c.chat, "/ontkoppel", 0))
	if _, linked, err := c.s.ChatAccount(t.Context(), c.chat); err != nil || linked {
		t.Fatal("/ontkoppel didn't unlink")
	}
}

// The status message follows the notices; an idle stop gets a message of its
// own; old texts are made neutral after the blanking.
func TestNoticesInTelegram(t *testing.T) {
	c := newBuyerChat(t)
	ctx := t.Context()
	a := c.ask("m1", time.Hour)
	if _, err := c.s.AnswerApproval(ctx, store.AnswerInput{ApprovalID: a.ID, Account: c.admin, Answer: buyer.Yes, Via: buyer.Dashboard}, *c.clock); err != nil {
		t.Fatal(err)
	}
	action, err := c.s.ClaimAction(ctx, "sender", *c.clock, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.s.FinishAction(ctx, action.ID, action.ClaimID, store.ActionResult{Sent: true}, *c.clock); err != nil {
		t.Fatal(err)
	}
	c.send()
	var status *tgMessage
	for _, m := range c.bot.sentTo("555") {
		if strings.Contains(m.Text, "Bod "+i18n.Euro(i18n.NL, 27000)) {
			status = &m
		}
	}
	if status == nil {
		t.Fatal("no status message with the bid")
	}
	before := c.bot.count()
	// Stopped as idle: the status message changes, and a message of its own.
	execSQL(t, c.s, `UPDATE negotiations SET last_event_at = $1`, c.clock.Add(-store.NegotiationIdle-time.Hour))
	if _, err := c.s.PruneNegotiations(ctx, *c.clock); err != nil {
		t.Fatal(err)
	}
	c.send()
	if got := c.bot.message(status.ID); !strings.Contains(got.Text, "30 dagen niets gebeurd. Gestopt.") {
		t.Fatalf("status after the idle stop: %q", got.Text)
	}
	notice := c.bot.last()
	if c.bot.count() != before+1 || !strings.Contains(notice.Text, "30 dagen niets gebeurd. Gestopt.") {
		t.Fatalf("no message of its own for the stop: %+v", notice)
	}
	c.send()
	if c.bot.count() != before+1 {
		t.Fatal("the notice went out twice")
	}
	// Blanked texts: the messages no longer show the seller's words, the
	// notice neither, and they are forgotten.
	execSQL(t, c.s, `UPDATE negotiations SET texts_cleared_at = $1, texts_cleared_seq = event_seq`, *c.clock)
	c.send()
	if n := countRows(t, c.s, `SELECT count(*) FROM telegram_buyer_messages`); n != 0 {
		t.Fatalf("%d rows left after the blanking", n)
	}
	for _, id := range []int64{101, status.ID, notice.ID} {
		if got := c.bot.message(id); strings.Contains(got.Text, "06-1") || !strings.Contains(got.Text, neutralText) {
			t.Fatalf("message %d after the blanking: %q", id, got.Text)
		}
	}
}

// A chat that moves to another account, a block and a wait.
func TestBuyerMessagesFollowTheChat(t *testing.T) {
	c := newBuyerChat(t)
	a := c.ask("m1", time.Hour)
	c.send()
	// The account links another chat: the question is asked there.
	execSQL(t, c.s, `UPDATE telegram_chats SET chat_id = 556 WHERE user_id = $1`, c.admin)
	c.send()
	if got := c.bot.last(); got.Chat != "556" || len(got.Buttons) != 2 || !strings.Contains(got.Buttons[0][0].Data, a.ID) {
		t.Fatalf("in the new chat: %+v", got)
	}
	// The old chat's message no longer shows the question, nor its buttons.
	if got := c.bot.message(101); got.Chat != "555" || len(got.Buttons) != 0 || strings.Contains(got.Text, "06-1") || !strings.Contains(got.Text, neutralText) {
		t.Fatalf("in the old chat: %+v", got)
	}
	// 429: the chat waits; 403: it counts as blocked.
	c.ask("m2", time.Hour)
	c.bot.status["556"] = 429
	c.send()
	var retry *time.Time
	if err := c.s.DB.QueryRow(t.Context(), `SELECT retry_at FROM telegram_chats WHERE chat_id = 556`).Scan(&retry); err != nil || retry == nil {
		t.Fatalf("no wait after a 429: %v", err)
	}
	execSQL(t, c.s, `UPDATE telegram_chats SET retry_at = NULL`)
	c.bot.status["556"] = 403
	c.send()
	if account, _, err := c.s.ChatAccount(t.Context(), 556); err != nil || !account.Blocked {
		t.Fatal("a 403 didn't block the chat")
	}
}

// Two web copies send at the same moment: the Sender lock lets one of them
// send, so the question goes out once.
func TestTwoWebCopiesSendOnce(t *testing.T) {
	c := newBuyerChat(t)
	c.ask("m1", time.Hour)
	other := *c.sender
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, s := range []*Sender{c.sender, &other} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = s.SendDue(t.Context())
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	c.send()
	if c.bot.count() != 1 {
		t.Fatalf("%d messages, want 1", c.bot.count())
	}
}

// Telegram refuses one message (a 400): it is tried a few times, and the
// chat doesn't wait for it.
func TestARefusedMessageDoesntHoldTheChat(t *testing.T) {
	c := newBuyerChat(t)
	c.ask("m1", time.Hour)
	c.bot.status["555"] = 400
	for range buyerAttempts + 1 {
		c.send()
	}
	var attempts int
	var retry *time.Time
	if err := c.s.DB.QueryRow(t.Context(), `SELECT m.attempts, c.retry_at FROM telegram_buyer_messages m JOIN telegram_chats c ON c.chat_id = m.chat_id WHERE m.kind = 'question'`).Scan(&attempts, &retry); err != nil {
		t.Fatal(err)
	}
	if attempts != buyerAttempts || retry != nil || c.bot.count() != 0 {
		t.Fatalf("attempts %d, retry %v, %d messages", attempts, retry, c.bot.count())
	}
	// Telegram takes it again: the next question still goes out.
	delete(c.bot.status, "555")
	c.ask("m2", time.Hour)
	c.send()
	if c.bot.count() != 1 {
		t.Fatalf("%d messages after the refusal, want 1", c.bot.count())
	}
}

// A stopped session is told once; a chat unlinked during the wait isn't
// told.
func TestSessionNoticesInTelegram(t *testing.T) {
	c := newBuyerChat(t)
	ctx := t.Context()
	if _, err := c.s.SetSessionStatus(ctx, c.admin, 0, store.SessionNeedsLogin, "", *c.clock); err != nil {
		t.Fatal(err)
	}
	before := c.bot.count()
	c.send()
	if c.bot.count() != before+1 || !strings.Contains(c.bot.last().Text, "uitgelogd bij Marktplaats") {
		t.Fatalf("no notice: %+v", c.bot.last())
	}
	c.send()
	if c.bot.count() != before+1 {
		t.Fatal("told twice")
	}
	// Connected again, stopped again; the chat is unlinked while the notice
	// waits its turn.
	if _, err := c.s.SetSessionStatus(ctx, c.admin, 1, store.SessionOK, "", *c.clock); err != nil {
		t.Fatal(err)
	}
	if _, err := c.s.SetSessionStatus(ctx, c.admin, 2, store.SessionBlocked, "", *c.clock); err != nil {
		t.Fatal(err)
	}
	c.sender.Pacer.Sleep = func(context.Context, time.Duration) error {
		execSQL(t, c.s, `DELETE FROM telegram_chats WHERE chat_id = $1`, c.chat)
		return nil
	}
	c.send()
	if c.bot.count() != before+1 {
		t.Fatalf("told a chat that isn't the account's: %+v", c.bot.last())
	}
}
