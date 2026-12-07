package monitor

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// sender is a sender on the loop's bot and clock.
func (l *telegramLoop) sender() *Sender {
	now := func() time.Time { return *l.clock }
	return &Sender{Store: l.s, TelegramBase: l.bot.URL, Now: now, Sleep: noSleep}
}

func (l *telegramLoop) sendDue(s *Sender) {
	l.t.Helper()
	if err := s.SendDue(l.t.Context()); err != nil {
		l.t.Fatal(err)
	}
}

// linkTo links a chat the way a user does, which turns on alerts for the products
// the account has by then.
func (l *telegramLoop) linkTo(user store.Account, chat int64) {
	l.t.Helper()
	l.updates++
	l.bot.queue(startUpdate(l.updates, chat, "/start "+l.code(user)))
	l.poll()
	l.bot.sent()
	l.bot.attempts[strconv.FormatInt(chat, 10)] = 0 // The answer doesn't count.
	if l.link(user).State != store.TelegramLinked {
		l.t.Fatal("not linked")
	}
}

// chatsOf is the chats of messages, in order.
func chatsOf(messages []botMessage) []string {
	chats := make([]string, len(messages))
	for i, m := range messages {
		chats[i] = m.Chat
	}
	return chats
}

func TestAlertsGoToTheirOwnersChat(t *testing.T) {
	l := newTelegramLoop(t)
	ann, bob := normalAccount(t, l.f, "ann@example.com"), normalAccount(t, l.f, "bob@example.com")
	if err := l.s.SetLanguage(t.Context(), bob.ID, i18n.EN); err != nil {
		t.Fatal(err)
	}
	annsProduct, bobsProduct := l.product(ann, "Spelcomputer", 30000), l.product(bob, "Game console", 30000)
	l.linkTo(ann, 555)
	l.linkTo(bob, 777)
	queueAlert(t, annsProduct, "m1", *l.clock)
	queueAlert(t, bobsProduct, "m2", *l.clock)

	l.sendDue(l.sender())

	sent := l.bot.sent()
	if len(sent) != 2 {
		t.Fatalf("%+v", sent)
	}
	for _, m := range sent {
		if !m.HTML {
			t.Errorf("not in the alert format: %+v", m)
		}
		switch m.Chat {
		case "555":
			if !strings.Contains(m.Text, "Spelcomputer") || !strings.Contains(m.Text, i18n.T(i18n.NL, "alert.reason.new")) {
				t.Errorf("Ann's chat got %q", m.Text)
			}
		case "777":
			if !strings.Contains(m.Text, "Game console") || !strings.Contains(m.Text, i18n.T(i18n.EN, "alert.reason.new")) {
				t.Errorf("Bob's chat got %q", m.Text)
			}
		default:
			t.Errorf("sent to chat %s", m.Chat)
		}
	}
	if mustStatus(t, annsProduct).SentAlerts != 1 || mustStatus(t, bobsProduct).SentAlerts != 1 {
		t.Fatal("the alerts weren't marked sent")
	}
}

// Alerts on without a chat happens for an admin's products right after this
// release: they wait, and the product says why.
func TestAnAccountWithoutAChatGetsNothing(t *testing.T) {
	l := newTelegramLoop(t)
	user := normalAccount(t, l.f, "ann@example.com")
	product := l.product(user, "PS5", 30000)
	queueAlert(t, product, "m1", *l.clock)
	execSQL(t, l.s, `UPDATE watches SET alerts_enabled = true WHERE id = $1`, product.Store.WatchID)

	l.sendDue(l.sender())

	if sent := l.bot.sent(); len(sent) != 0 {
		t.Fatalf("%+v", sent)
	}
	st := mustStatus(t, product)
	if st.PendingAlerts != 1 || st.LastActionError != errNoTelegram {
		t.Fatalf("%+v", st)
	}
	l.linkTo(user, 555)
	l.sendDue(l.sender())
	if sent := l.bot.sent(); len(sent) != 1 || sent[0].Chat != "555" {
		t.Fatalf("%+v", sent)
	}
}

// Each pass gives every chat one alert, at most one a second per chat.
func TestOneBusyChatDoesntHoldUpAnother(t *testing.T) {
	l := newTelegramLoop(t)
	ann, bob := normalAccount(t, l.f, "ann@example.com"), normalAccount(t, l.f, "bob@example.com")
	annsProduct, bobsProduct := l.product(ann, "PS5", 30000), l.product(bob, "Fiets", 30000)
	l.linkTo(ann, 555)
	l.linkTo(bob, 777)
	for _, id := range []string{"m1", "m2", "m3"} {
		queueAlert(t, annsProduct, id, *l.clock)
	}
	*l.clock = l.clock.Add(time.Second)
	queueAlert(t, bobsProduct, "m9", *l.clock)
	var slept []time.Duration
	sender := l.sender()
	sender.Sleep = func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		*l.clock = l.clock.Add(d)
		return nil
	}

	l.sendDue(sender)

	if got := chatsOf(l.bot.sent()); !slices.Equal(got, []string{"555", "777", "555", "555"}) {
		t.Fatal(got)
	}
	// Bob waits for the bot's limit, and Ann for a second from her last message.
	want := []time.Duration{perBotGap, perChatGap - perBotGap, perChatGap}
	if !slices.Equal(slept, want) {
		t.Fatalf("slept %v, want %v", slept, want)
	}
}

// One busy product doesn't hold up the account's other ones.
func TestAChatsProductsTakeTurns(t *testing.T) {
	l := newTelegramLoop(t)
	user := manyProducts(t, l.f, "ann@example.com")
	busy, quiet := l.product(user, "Spelcomputer", 30000), l.product(user, "Fiets", 30000)
	l.linkTo(user, 555)
	for _, id := range []string{"m1", "m2", "m3"} {
		queueAlert(t, busy, id, *l.clock)
	}
	*l.clock = l.clock.Add(time.Second)
	queueAlert(t, quiet, "m9", *l.clock)

	l.sendDue(l.sender())

	sent := l.bot.sent()
	if len(sent) != 4 {
		t.Fatalf("%+v", sent)
	}
	for i, query := range []string{"Spelcomputer", "Fiets", "Spelcomputer", "Spelcomputer"} {
		if !strings.Contains(sent[i].Text, query) {
			t.Errorf("message %d: no %s in %q", i, query, sent[i].Text)
		}
	}
}

// A round ends after a number of turns, and the next one reads what's waiting anew.
func TestARoundHasALimit(t *testing.T) {
	l := newTelegramLoop(t)
	user := manyProducts(t, l.f, "ann@example.com")
	one, other := l.product(user, "PS5", 30000), l.product(user, "Fiets", 30000)
	l.linkTo(user, 555)
	for i := range senderPasses/2 + 1 {
		queueAlert(t, one, fmt.Sprintf("m%d", i), *l.clock)
		queueAlert(t, other, fmt.Sprintf("a%d", i), *l.clock)
	}
	sender := l.sender()
	l.sendDue(sender)
	if sent := l.bot.sent(); len(sent) != senderPasses {
		t.Fatal(len(sent))
	}
	l.sendDue(sender)
	if sent := l.bot.sent(); len(sent) != 2 {
		t.Fatal(len(sent))
	}
}

func TestA429MakesOneChatWait(t *testing.T) {
	l := newTelegramLoop(t)
	ann, bob := normalAccount(t, l.f, "ann@example.com"), normalAccount(t, l.f, "bob@example.com")
	annsProduct, bobsProduct := l.product(ann, "PS5", 30000), l.product(bob, "Fiets", 30000)
	l.linkTo(ann, 555)
	l.linkTo(bob, 777)
	queueAlert(t, annsProduct, "m1", *l.clock)
	*l.clock = l.clock.Add(time.Second)
	queueAlert(t, bobsProduct, "m2", *l.clock)
	l.bot.chatStatus["555"] = 429
	sender := l.sender()

	l.sendDue(sender)

	if got := chatsOf(l.bot.sent()); !slices.Equal(got, []string{"777"}) {
		t.Fatal(got)
	}
	if st := mustStatus(t, annsProduct); st.PendingAlerts != 1 || st.TelegramRetryMS != 0 {
		t.Fatalf("%+v", st)
	}
	// Telegram said 42 seconds.
	l.bot.attempts["555"] = 0
	*l.clock = l.clock.Add(41 * time.Second)
	l.sendDue(sender)
	if l.bot.attempts["555"] != 0 {
		t.Fatal("asked Telegram again during the wait")
	}
	delete(l.bot.chatStatus, "555")
	*l.clock = l.clock.Add(2 * time.Second)
	l.sendDue(sender)
	if got := chatsOf(l.bot.sent()); !slices.Equal(got, []string{"555"}) {
		t.Fatal(got)
	}
}

// A 400 may be one bad alert: the chat waits 5 minutes and isn't blocked, and
// Telegram's reason is in the log.
func TestA400MakesOneChatWait(t *testing.T) {
	l := newTelegramLoop(t)
	ann, bob := normalAccount(t, l.f, "ann@example.com"), normalAccount(t, l.f, "bob@example.com")
	annsProduct, bobsProduct := l.product(ann, "PS5", 30000), l.product(bob, "Fiets", 30000)
	l.linkTo(ann, 555)
	l.linkTo(bob, 777)
	queueAlert(t, annsProduct, "m1", *l.clock)
	*l.clock = l.clock.Add(time.Second)
	queueAlert(t, bobsProduct, "m2", *l.clock)
	l.bot.chatStatus["555"] = 400
	var log bytes.Buffer
	sender := l.sender()
	sender.Logger = slog.New(slog.NewTextHandler(&log, nil))

	l.sendDue(sender)

	if got := chatsOf(l.bot.sent()); !slices.Equal(got, []string{"777"}) {
		t.Fatal(got)
	}
	if !strings.Contains(log.String(), "chat not found") {
		t.Fatalf("Telegram's reason isn't logged: %s", log.String())
	}
	if l.link(ann).State != store.TelegramLinked || !mustView(t, annsProduct).Config.Notifications.Enabled || mustStatus(t, annsProduct).PendingAlerts != 1 {
		t.Fatal("a 400 counted as a block")
	}
	l.bot.attempts["555"] = 0
	*l.clock = l.clock.Add(4 * time.Minute)
	l.sendDue(sender)
	if l.bot.attempts["555"] != 0 {
		t.Fatal("asked Telegram again during the wait")
	}
	*l.clock = l.clock.Add(2 * time.Minute)
	l.sendDue(sender)
	if l.bot.attempts["555"] != 1 {
		t.Fatal("not tried again after the wait")
	}
}

func TestA403MarksTheChatBlocked(t *testing.T) {
	l := newTelegramLoop(t)
	ann, bob := normalAccount(t, l.f, "ann@example.com"), normalAccount(t, l.f, "bob@example.com")
	annsProduct, bobsProduct := l.product(ann, "PS5", 30000), l.product(bob, "Fiets", 30000)
	l.linkTo(ann, 555)
	l.linkTo(bob, 777)
	queueAlert(t, annsProduct, "m1", *l.clock)
	queueAlert(t, annsProduct, "m2", *l.clock)
	*l.clock = l.clock.Add(time.Second)
	queueAlert(t, bobsProduct, "m3", *l.clock)
	l.bot.chatStatus["555"] = 403

	l.sendDue(l.sender())

	if got := chatsOf(l.bot.sent()); !slices.Equal(got, []string{"777"}) {
		t.Fatal(got)
	}
	if l.link(ann).State != store.TelegramBlocked {
		t.Fatal("a 403 didn't mark the chat blocked")
	}
	if mustView(t, annsProduct).Config.Notifications.Enabled || mustStatus(t, annsProduct).PendingAlerts != 0 {
		t.Fatal("a 403 didn't stop the alerts")
	}
	if l.bot.attempts["555"] != 1 {
		t.Fatalf("%d tries after the chat blocked the bot", l.bot.attempts["555"])
	}
	if l.link(bob).State != store.TelegramLinked {
		t.Fatal("another chat was marked blocked")
	}
}

// A bad token or an outage says nothing about one chat: everyone waits, and nobody
// is marked blocked.
func TestAnythingElsePausesEveryChat(t *testing.T) {
	for name, status := range map[string]int{"bad token": 401, "outage": 502, "network": 0} {
		t.Run(name, func(t *testing.T) {
			l := newTelegramLoop(t)
			ann, bob := normalAccount(t, l.f, "ann@example.com"), normalAccount(t, l.f, "bob@example.com")
			annsProduct, bobsProduct := l.product(ann, "PS5", 30000), l.product(bob, "Fiets", 30000)
			l.linkTo(ann, 555)
			l.linkTo(bob, 777)
			queueAlert(t, annsProduct, "m1", *l.clock)
			*l.clock = l.clock.Add(time.Second)
			queueAlert(t, bobsProduct, "m2", *l.clock)
			sender := l.sender()
			if status == 0 {
				gone := httptest.NewServer(http.NotFoundHandler())
				gone.Close()
				sender.TelegramBase = gone.URL
			}
			l.bot.sendStatus = status

			if err := sender.SendDue(t.Context()); err == nil {
				t.Fatal("no error reported")
			}

			if l.bot.attempts["777"] != 0 {
				t.Fatal("went on to the next chat")
			}
			st := mustStatus(t, annsProduct)
			if st.PendingAlerts != 1 || st.TelegramRetryMS < l.clock.Add(4*time.Minute).UnixMilli() {
				t.Fatalf("%+v", st)
			}
			if l.link(ann).State != store.TelegramLinked || !mustView(t, annsProduct).Config.Notifications.Enabled {
				t.Fatal("the chat paid for an outage")
			}
			// Nobody is asked during the pause.
			l.bot.attempts["555"] = 0
			l.sendDue(sender)
			if l.bot.attempts["555"] != 0 || l.bot.attempts["777"] != 0 {
				t.Fatal("asked Telegram during the pause")
			}
			sender.TelegramBase, l.bot.sendStatus = l.bot.URL, 200
			*l.clock = l.clock.Add(6 * time.Minute)
			l.sendDue(sender)
			if sent := l.bot.sent(); len(sent) != 2 {
				t.Fatalf("%+v", sent)
			}
		})
	}
}

// One watch that can't be read doesn't hold up the other chats.
func TestAWatchThatFailsDoesntHoldUpTheOthers(t *testing.T) {
	l := newTelegramLoop(t)
	ann, bob := normalAccount(t, l.f, "ann@example.com"), normalAccount(t, l.f, "bob@example.com")
	annsProduct, bobsProduct := l.product(ann, "PS5", 30000), l.product(bob, "Fiets", 30000)
	l.linkTo(ann, 555)
	l.linkTo(bob, 777)
	queueAlert(t, annsProduct, "m1", *l.clock)
	queueAlert(t, bobsProduct, "m2", *l.clock)
	execSQL(t, l.s, `UPDATE watches SET include_keywords = ARRAY[''] WHERE id = $1`, annsProduct.Store.WatchID)

	if err := l.sender().SendDue(t.Context()); err == nil || !strings.Contains(err.Error(), annsProduct.Store.WatchID) {
		t.Fatal(err)
	}
	if got := chatsOf(l.bot.sent()); !slices.Equal(got, []string{"777"}) {
		t.Fatal(got)
	}
}

// Without a bot the alerts wait.
func TestNoBotMeansNoAlerts(t *testing.T) {
	l := newTelegramLoop(t)
	user := normalAccount(t, l.f, "ann@example.com")
	product := l.product(user, "PS5", 30000)
	l.linkTo(user, 555)
	queueAlert(t, product, "m1", *l.clock)
	setBotToken(t, l.s, "")

	l.sendDue(l.sender())

	if l.bot.attempts["555"] != 0 || mustStatus(t, product).PendingAlerts != 1 {
		t.Fatal("the alert didn't wait")
	}
}

// Unblocking lets the alerts that come after it through.
func TestAlertsGoOutAgainAfterUnblocking(t *testing.T) {
	l := newTelegramLoop(t)
	user := normalAccount(t, l.f, "ann@example.com")
	product := l.product(user, "PS5", 30000)
	l.linkTo(user, 555)
	l.bot.queue(memberUpdate(50, 555, "kicked"))
	l.poll()
	if mustView(t, product).Config.Notifications.Enabled {
		t.Fatal("alerts stayed on")
	}
	l.bot.queue(memberUpdate(51, 555, "member"))
	l.poll()
	queueAlert(t, product, "m1", *l.clock)
	l.sendDue(l.sender())
	if sent := l.bot.sent(); len(sent) != 1 || sent[0].Chat != "555" {
		t.Fatalf("%+v", sent)
	}
}
