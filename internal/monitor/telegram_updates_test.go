package monitor

import (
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

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/store"
)

// fakeBot is Telegram's Bot API, for one bot.
type fakeBot struct {
	*httptest.Server
	mu         sync.Mutex
	botID      int64
	username   string
	updates    []string // Answers to the next polls, one JSON array each.
	offsets    []any
	getMes     int
	messages   []botMessage
	sendStatus int
	chatStatus map[string]int // Overrides sendStatus for a chat.
	attempts   map[string]int // Messages tried per chat, also the refused ones.
	onPoll     func()         // Runs during a poll, with the bot's lock held.
}

type botMessage struct {
	Chat string
	Text string
	HTML bool
	// The button under the message, as "label -> url".
	Button string
}

func newFakeBot(t *testing.T) *fakeBot {
	t.Helper()
	bot := &fakeBot{botID: 99, username: "TestBot", sendStatus: 200, chatStatus: map[string]int{}, attempts: map[string]int{}}
	bot.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bot.mu.Lock()
		defer bot.mu.Unlock()
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			bot.getMes++
			fmt.Fprintf(w, `{"ok":true,"result":{"id":%d,"is_bot":true,"username":%q}}`, bot.botID, bot.username)
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			bot.offsets = append(bot.offsets, payload["offset"])
			if bot.onPoll != nil {
				bot.onPoll()
			}
			answer := "[]"
			if len(bot.updates) > 0 {
				answer, bot.updates = bot.updates[0], bot.updates[1:]
			}
			fmt.Fprintf(w, `{"ok":true,"result":%s}`, answer)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			chat, _ := payload["chat_id"].(string)
			text, _ := payload["text"].(string)
			bot.attempts[chat]++
			status := bot.sendStatus
			if override, ok := bot.chatStatus[chat]; ok {
				status = override
			}
			if status != 200 {
				w.WriteHeader(status)
				io.WriteString(w, telegramRefusal(status))
				return
			}
			_, html := payload["parse_mode"]
			button := ""
			if markup, ok := payload["reply_markup"].(map[string]any); ok {
				first := markup["inline_keyboard"].([]any)[0].([]any)[0].(map[string]any)
				button = fmt.Sprint(first["text"], " -> ", first["url"])
			}
			bot.messages = append(bot.messages, botMessage{chat, text, html, button})
			io.WriteString(w, `{"ok":true,"result":{}}`)
		default:
			t.Error("unexpected call", r.URL.Path)
		}
	}))
	t.Cleanup(bot.Close)
	return bot
}

// telegramRefusal is the body of a refusal, as Telegram writes it.
func telegramRefusal(status int) string {
	switch status {
	case 400:
		return `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`
	case 401:
		return `{"ok":false,"error_code":401,"description":"Unauthorized"}`
	case 403:
		return `{"ok":false,"error_code":403,"description":"Forbidden: bot was blocked by the user"}`
	case 429:
		return `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 42","parameters":{"retry_after":42}}`
	}
	return `Bad gateway`
}

func (b *fakeBot) queue(update string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.updates = append(b.updates, "["+update+"]")
}

func (b *fakeBot) sent() []botMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.messages
	b.messages = nil
	return out
}

func startUpdate(id int64, chat int64, text string) string {
	return fmt.Sprintf(`{"update_id":%d,"message":{"text":%q,"chat":{"id":%d,"type":"private","first_name":"Sam"},"from":{"language_code":"nl"}}}`, id, text, chat)
}

func groupUpdate(id int64, chat int64, text string) string {
	return fmt.Sprintf(`{"update_id":%d,"message":{"text":%q,"chat":{"id":%d,"type":"group"}}}`, id, text, chat)
}

func memberUpdate(id int64, chat int64, status string) string {
	return fmt.Sprintf(`{"update_id":%d,"my_chat_member":{"chat":{"id":%d,"type":"private"},"new_chat_member":{"status":%q}}}`, id, chat, status)
}

// telegramLoop is a fleet with a bot, its update loop and a clock.
type telegramLoop struct {
	t     *testing.T
	f     *Fleet
	s     *store.Store
	bot   *fakeBot
	u     *TelegramUpdates
	clock *time.Time
	// The last update ID linkTo used.
	updates int64
}

func newTelegramLoop(t *testing.T) *telegramLoop {
	t.Helper()
	f := testFleet(t)
	setBotToken(t, f.Primary.Store, "123:FAKE_TOKEN")
	bot := newFakeBot(t)
	now := time.Now()
	l := &telegramLoop{t: t, f: f, s: f.Primary.Store, bot: bot, clock: &now}
	l.u = l.loop()
	return l
}

// loop is a new update loop on the same databases, as after a restart.
func (l *telegramLoop) loop() *TelegramUpdates {
	now := func() time.Time { return *l.clock }
	return &TelegramUpdates{Store: l.s, Pacer: &Pacer{Now: now, Sleep: noSleep}, Site: "https://domein.nl", TelegramBase: l.bot.URL, Now: now, PollTimeout: time.Second}
}

func (l *telegramLoop) poll() {
	l.t.Helper()
	if err := l.u.Poll(l.t.Context()); err != nil {
		l.t.Fatal(err)
	}
}

func (l *telegramLoop) code(user store.Account) string {
	l.t.Helper()
	code, _, err := l.s.NewTelegramCode(l.t.Context(), user.ID, *l.clock)
	if err != nil {
		l.t.Fatal(err)
	}
	return code
}

// product makes a product of user, with a maximum price when cents isn't 0.
func (l *telegramLoop) product(user store.Account, query string, cents int64) *Manager {
	l.t.Helper()
	cfg := manualTestConfig()
	cfg.Search.Query = query
	if cents != 0 {
		cfg.Notifications.MaxPrice = ptr(marktplaats.Money(cents))
	}
	view, err := l.f.CreateFor(cfg, user, nil)
	if err != nil {
		l.t.Fatal(err)
	}
	m, err := l.f.Lookup(view.ID)
	if err != nil {
		l.t.Fatal(err)
	}
	return m
}

func (l *telegramLoop) link(user store.Account) store.TelegramLink {
	l.t.Helper()
	link, err := l.s.TelegramLink(l.t.Context(), user.ID)
	if err != nil {
		l.t.Fatal(err)
	}
	return link
}

// queueAlert gives a product a pending alert.
func queueAlert(t *testing.T, m *Manager, id string, now time.Time) config.Config {
	t.Helper()
	c := manualTestConfig()
	c.Search.Query = mustView(t, m).Config.Search.Query
	c.Notifications.Enabled = true
	c.Monitor.NotifyExisting = true
	mustRecord(t, m.Store, []marktplaats.Product{sample(id, 20000)}, c, now)
	if mustStatus(t, m).PendingAlerts == 0 {
		t.Fatal("no alert queued")
	}
	return c
}

func TestStartWithACodeLinksTheChat(t *testing.T) {
	l := newTelegramLoop(t)
	user := manyProducts(t, l.f, "ann@example.com")
	withPrice := l.product(user, "PS5 Slim <nieuw>", 30000)
	noPrice := l.product(user, "Fiets", 0)
	revision := mustView(t, withPrice).Revision
	execSQL(t, l.s, `UPDATE telegram_credentials SET chat_id = '456'`)

	l.bot.queue(startUpdate(10, 555, "/start "+l.code(user)))
	l.poll()

	if link := l.link(user); link.State != store.TelegramLinked || link.FirstName != "Sam" || link.Bot != "TestBot" {
		t.Fatalf("%+v", link)
	}
	on := mustView(t, withPrice)
	if !on.Config.Notifications.Enabled || on.Revision != revision+1 {
		t.Fatalf("alerts on a product with a price: %+v", on.Config.Notifications)
	}
	if mustView(t, noPrice).Config.Notifications.Enabled {
		t.Fatal("alerts turned on for a product without a maximum price")
	}
	sent := l.bot.sent()
	if len(sent) != 2 || sent[0].Chat != "555" || sent[0].HTML || sent[1].Chat != "555" || !sent[1].HTML {
		t.Fatalf("%+v", sent)
	}
	// Plain text: a "<" in a product name can't break it. A button leads back to the site.
	for _, want := range []string{"ann@example.com", "PS5 Slim <nieuw> (tot €300)", "/ontkoppel"} {
		if !strings.Contains(sent[0].Text, want) {
			t.Errorf("no %q in %q", want, sent[0].Text)
		}
	}
	if sent[0].Button != "Terug naar Marktplaats Monitor -> https://domein.nl/" {
		t.Errorf("button %q", sent[0].Button)
	}
	// Then an example alert for the product with a price, a little under it, that says what it is.
	for _, want := range []string{"<i>Zo ziet een melding eruit. Dit is een voorbeeld, geen echte advertentie.</i>", "<b>PS5 Slim &lt;nieuw&gt;</b>", "€279", "Voorbeeld · PS5 Slim &lt;nieuw&gt;", `href="https://www.marktplaats.nl/q/PS5+Slim+%3Cnieuw%3E/"`} {
		if !strings.Contains(sent[1].Text, want) {
			t.Errorf("no %q in %q", want, sent[1].Text)
		}
	}
	// A rollback must not send users' alerts to the old shared chat.
	var shared string
	if err := l.s.DB.QueryRow(t.Context(), `SELECT chat_id FROM telegram_credentials`).Scan(&shared); err != nil || shared != "" {
		t.Fatalf("the shared chat is %q, %v", shared, err)
	}
}

func TestLinkingWithoutAPublicSiteOrAMaxSendsLess(t *testing.T) {
	l := newTelegramLoop(t)
	l.u.Site = "http://localhost:8080" // Telegram refuses a button to it.
	user := normalAccount(t, l.f, "ann@example.com")
	l.product(user, "Fiets", 0)

	l.bot.queue(startUpdate(10, 555, "/start "+l.code(user)))
	l.poll()
	// No button, and no example without a product that alerts.
	if sent := l.bot.sent(); len(sent) != 1 || sent[0].Button != "" || !strings.HasPrefix(sent[0].Text, "Gekoppeld.") {
		t.Fatalf("%+v", sent)
	}
}

// Linking an account to a new chat tells its old chat (#93): the chat that
// answers the AI buyer mustn't move without it being said there.
func TestARelinkTellsTheOldChat(t *testing.T) {
	l := newTelegramLoop(t)
	user := normalAccount(t, l.f, "ann@example.com")
	l.bot.queue(startUpdate(1, 555, "/start "+l.code(user)))
	l.poll()
	l.bot.sent()
	*l.clock = l.clock.Add(time.Minute)
	l.bot.queue(startUpdate(2, 556, "/start "+l.code(user)))
	l.poll()
	told := false
	for _, m := range l.bot.sent() {
		told = told || m.Chat == "555" && strings.Contains(m.Text, "ann@example.com is nu aan een andere Telegram-chat gekoppeld")
	}
	if !told {
		t.Fatal("the old chat wasn't told")
	}
	// Linking the same chat again tells nobody.
	*l.clock = l.clock.Add(time.Minute)
	l.bot.queue(startUpdate(3, 556, "/start "+l.code(user)))
	l.poll()
	for _, m := range l.bot.sent() {
		if strings.Contains(m.Text, "andere Telegram-chat") {
			t.Fatalf("a relink of the same chat told %s", m.Chat)
		}
	}
}

func TestAStartThatDoesntLink(t *testing.T) {
	l := newTelegramLoop(t)
	user := normalAccount(t, l.f, "ann@example.com")
	used := l.code(user)
	l.bot.queue(startUpdate(1, 555, "/start "+used))
	l.poll()
	if _, err := l.s.UnlinkTelegram(t.Context(), user.ID, *l.clock); err != nil {
		t.Fatal(err)
	}
	l.bot.sent()

	replaced := l.code(user)
	l.code(user)
	expired := l.code(user)
	*l.clock = l.clock.Add(11 * time.Minute)

	for name, code := range map[string]string{"used": used, "replaced": replaced, "expired": expired, "made up": "abc"} {
		*l.clock = l.clock.Add(time.Minute) // Past the limit on simple answers.
		l.bot.queue(startUpdate(int64(100+len(code)), 555, "/start "+code))
		l.poll()
		if l.link(user).State != store.TelegramNotLinked {
			t.Fatal(name, "linked the chat")
		}
		sent := l.bot.sent()
		if len(sent) != 1 || !strings.Contains(sent[0].Text, "werkt niet meer") || !strings.Contains(sent[0].Text, "https://domein.nl") {
			t.Fatalf("%s: %+v", name, sent)
		}
	}
}

func TestGroupsAndOtherMessagesGetTheHelpText(t *testing.T) {
	l := newTelegramLoop(t)
	user := normalAccount(t, l.f, "ann@example.com")
	code := l.code(user)
	for i, update := range []string{
		groupUpdate(1, -7, "/start@TestBot "+code),
		startUpdate(2, 555, "/start"),
		startUpdate(3, 556, "hallo"),
	} {
		l.bot.queue(update)
		l.poll()
		sent := l.bot.sent()
		if len(sent) != 1 || !strings.Contains(sent[0].Text, "Ik stuur alleen meldingen") || !strings.Contains(sent[0].Text, "https://domein.nl") {
			t.Fatalf("%d: %+v", i, sent)
		}
	}
	// Other talk in a group gets no answer, and a group's /start doesn't use the code.
	l.bot.queue(groupUpdate(4, -8, "/help"))
	l.poll()
	if sent := l.bot.sent(); len(sent) != 0 {
		t.Fatalf("%+v", sent)
	}
	if l.link(user).State != store.TelegramNotLinked {
		t.Fatal("a group linked the account")
	}
	l.bot.queue(startUpdate(5, 555, "/start "+code))
	l.poll()
	if l.link(user).State != store.TelegramLinked {
		t.Fatal("the group used up the code")
	}
}

// Another account's link doesn't take a linked chat over: the chat is told to
// unlink first, and the code still works after that (#115).
func TestAChatOnlyMovesAfterAnUnlink(t *testing.T) {
	l := newTelegramLoop(t)
	ann, bob := normalAccount(t, l.f, "ann@example.com"), normalAccount(t, l.f, "bob@example.com")
	annsProduct := l.product(ann, "PS5", 30000)
	l.bot.queue(startUpdate(1, 555, "/start "+l.code(ann)))
	l.poll()
	queueAlert(t, annsProduct, "m1", *l.clock)
	l.bot.sent()

	// Another answer just now doesn't hold the refusal back.
	l.bot.queue(startUpdate(2, 555, "hoi"))
	l.poll()
	if sent := l.bot.sent(); len(sent) != 1 {
		t.Fatalf("the help: %+v", sent)
	}
	bobs := l.code(bob)
	l.bot.queue(startUpdate(3, 555, "/start "+bobs))
	l.poll()
	if l.link(ann).State != store.TelegramLinked || l.link(bob).State != store.TelegramNotLinked {
		t.Fatalf("moved: %+v %+v", l.link(ann), l.link(bob))
	}
	if !mustView(t, annsProduct).Config.Notifications.Enabled || mustStatus(t, annsProduct).PendingAlerts != 1 {
		t.Fatal("the chat's own alerts stopped")
	}
	sent := l.bot.sent()
	if len(sent) != 1 || !strings.Contains(sent[0].Text, "a•••@example.com") || !strings.Contains(sent[0].Text, "b•••@example.com") || !strings.Contains(sent[0].Text, "/ontkoppel") || strings.Contains(sent[0].Text, "bob@") {
		t.Fatalf("%+v", sent)
	}
	// Handled: the next poll asks for the update after it.
	if offset, err := l.s.TelegramOffset(t.Context(), *l.clock); err != nil || offset != 4 {
		t.Fatalf("offset %d, %v", offset, err)
	}
	// The same link again at once: still refused, but not said twice.
	l.bot.offsets = nil
	l.bot.queue(startUpdate(4, 555, "/start "+bobs))
	l.poll()
	if len(l.bot.offsets) != 1 || l.bot.offsets[0] != float64(4) {
		t.Fatal("offsets", l.bot.offsets)
	}
	if sent := l.bot.sent(); len(sent) != 0 || l.link(ann).State != store.TelegramLinked {
		t.Fatalf("the refusal again: %+v", sent)
	}

	// At once after the refusal, the unlink is still answered.
	l.bot.queue(startUpdate(5, 555, "/ontkoppel"))
	l.poll()
	if sent := l.bot.sent(); len(sent) != 1 {
		t.Fatalf("the unlink's answer: %+v", sent)
	}
	l.bot.queue(startUpdate(6, 555, "/start "+bobs))
	l.poll()
	if l.link(ann).State != store.TelegramNotLinked || l.link(bob).State != store.TelegramLinked {
		t.Fatalf("after the unlink: %+v %+v", l.link(ann), l.link(bob))
	}
	// The chat's own account links again without a question.
	l.bot.sent()
	l.bot.queue(startUpdate(7, 555, "/start "+l.code(bob)))
	l.poll()
	if sent := l.bot.sent(); l.link(bob).State != store.TelegramLinked || len(sent) == 0 || strings.Contains(sent[0].Text, "hoort bij") {
		t.Fatalf("the same account again: %+v", sent)
	}
}

func TestLinkingAnotherChatMovesTheAccount(t *testing.T) {
	l := newTelegramLoop(t)
	user := normalAccount(t, l.f, "ann@example.com")
	l.bot.queue(startUpdate(1, 555, "/start "+l.code(user)))
	l.poll()
	l.bot.queue(startUpdate(2, 777, "/start "+l.code(user)))
	l.poll()
	var chats int
	var chat int64
	if err := l.s.DB.QueryRow(t.Context(), `SELECT count(*), max(chat_id) FROM telegram_chats`).Scan(&chats, &chat); err != nil || chats != 1 || chat != 777 {
		t.Fatal(chats, chat, err)
	}
}

func TestStopUnlinksAndBlockingTurnsAlertsOff(t *testing.T) {
	for _, test := range []struct {
		name   string
		update string
		state  string
		reply  string
	}{
		{"ontkoppel", startUpdate(2, 555, "/ontkoppel"), store.TelegramNotLinked, "Ontkoppeld"},
		{"unlink", startUpdate(2, 555, "/unlink"), store.TelegramNotLinked, "Ontkoppeld"},
		{"block", memberUpdate(2, 555, "kicked"), store.TelegramBlocked, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			l := newTelegramLoop(t)
			user := normalAccount(t, l.f, "ann@example.com")
			product := l.product(user, "PS5", 30000)
			l.bot.queue(startUpdate(1, 555, "/start "+l.code(user)))
			l.poll()
			queueAlert(t, product, "m1", *l.clock)
			l.bot.sent()

			l.bot.queue(test.update)
			l.poll()

			if got := l.link(user).State; got != test.state {
				t.Fatal(got)
			}
			if mustView(t, product).Config.Notifications.Enabled || mustStatus(t, product).PendingAlerts != 0 {
				t.Fatal("alerts didn't stop")
			}
			sent := l.bot.sent()
			if test.reply == "" && len(sent) != 0 || test.reply != "" && (len(sent) != 1 || !strings.Contains(sent[0].Text, test.reply)) {
				t.Fatalf("%+v", sent)
			}
		})
	}
}

// /stop is one thing for everyone (#83): an account without the AI buyer
// stays linked, keeps its alerts and is told how to unlink.
func TestStopWithoutTheBuyerKeepsTheLink(t *testing.T) {
	l := newTelegramLoop(t)
	user := normalAccount(t, l.f, "ann@example.com")
	product := l.product(user, "PS5", 30000)
	l.bot.queue(startUpdate(1, 555, "/start "+l.code(user)))
	l.poll()
	l.bot.sent()
	l.bot.queue(startUpdate(2, 555, "/stop"))
	l.poll()
	if got := l.link(user).State; got != store.TelegramLinked {
		t.Fatal(got)
	}
	if !mustView(t, product).Config.Notifications.Enabled {
		t.Fatal("alerts went off")
	}
	sent := l.bot.sent()
	if len(sent) != 1 || !strings.Contains(sent[0].Text, "/ontkoppel") {
		t.Fatalf("%+v", sent)
	}
}

// The blocked card tells people to unblock the bot, so that has to work.
func TestUnblockingRestoresTheLink(t *testing.T) {
	l := newTelegramLoop(t)
	user := normalAccount(t, l.f, "ann@example.com")
	product := l.product(user, "PS5", 30000)
	l.bot.queue(startUpdate(1, 555, "/start "+l.code(user)))
	l.poll()
	l.bot.queue(memberUpdate(2, 555, "kicked"))
	l.poll()
	if mustView(t, product).Config.Notifications.Enabled {
		t.Fatal("alerts stayed on")
	}
	l.bot.queue(memberUpdate(3, 555, "member"))
	l.poll()
	if l.link(user).State != store.TelegramLinked || !mustView(t, product).Config.Notifications.Enabled {
		t.Fatalf("%+v", l.link(user))
	}
}

func TestBlocksFromChatsWithoutAnAccountAreIgnored(t *testing.T) {
	l := newTelegramLoop(t)
	for i, update := range []string{memberUpdate(1, 900, "kicked"), memberUpdate(2, 900, "member"), startUpdate(3, 900, "/stop")} {
		l.bot.queue(update)
		l.poll()
		if offset, err := l.s.TelegramOffset(t.Context(), *l.clock); err != nil || offset != int64(i+2) {
			t.Fatal(offset, err)
		}
	}
}

func TestTheOffsetSurvivesARestart(t *testing.T) {
	l := newTelegramLoop(t)
	l.bot.queue(startUpdate(41, 555, "hallo") + "," + startUpdate(42, 556, "hallo"))
	l.poll()
	l.u = l.loop()
	l.poll()
	if len(l.bot.offsets) != 2 || l.bot.offsets[0] != nil || l.bot.offsets[1] != float64(43) {
		t.Fatal(l.bot.offsets)
	}
	// The new copy asked which bot this is, and it's the same one.
	if l.bot.getMes != 2 {
		t.Fatal(l.bot.getMes)
	}
}

// After a week without updates, Telegram picks a random ID for the next one, so a
// stored offset could skip it and a /start would be lost.
func TestAnOldOffsetIsLeftOut(t *testing.T) {
	l := newTelegramLoop(t)
	l.bot.queue(startUpdate(41, 555, "hallo"))
	l.poll()
	*l.clock = l.clock.Add(5 * 24 * time.Hour)
	l.poll()
	*l.clock = l.clock.Add(2 * 24 * time.Hour)
	l.poll()
	if len(l.bot.offsets) != 3 || l.bot.offsets[1] != float64(42) || l.bot.offsets[2] != nil {
		t.Fatal(l.bot.offsets)
	}
}

func TestATokenForAnotherBotStartsOver(t *testing.T) {
	l := newTelegramLoop(t)
	user := normalAccount(t, l.f, "ann@example.com")
	product := l.product(user, "PS5", 30000)
	l.bot.queue(startUpdate(41, 555, "/start "+l.code(user)))
	l.poll()
	stale := l.code(user)
	queueAlert(t, product, "m1", *l.clock)

	// The same bot with a new token changes nothing.
	setBotToken(t, l.s, "123:NEW_TOKEN")
	l.poll()
	if l.link(user).State != store.TelegramLinked {
		t.Fatal("a new token for the same bot removed the link")
	}

	l.bot.mu.Lock()
	l.bot.botID, l.bot.username = 100, "OtherBot"
	l.bot.offsets = nil
	l.bot.mu.Unlock()
	setBotToken(t, l.s, "124:OTHER_TOKEN")
	l.poll()

	if link := l.link(user); link.State != store.TelegramNotLinked || link.Bot != "OtherBot" {
		t.Fatalf("%+v", link)
	}
	if mustView(t, product).Config.Notifications.Enabled || mustStatus(t, product).PendingAlerts != 0 {
		t.Fatal("alerts stayed on")
	}
	if len(l.bot.offsets) != 1 || l.bot.offsets[0] != nil {
		t.Fatal("the old offset went to the new bot", l.bot.offsets)
	}
	// A link made for the old bot doesn't work any more.
	if linked, err := l.s.LinkTelegramChat(t.Context(), 0, stale, 555, "Sam", *l.clock); err != nil || linked.Linked {
		t.Fatal(linked, err)
	}
}

// Anyone can message the bot, so its simple answers are limited per chat.
func TestSimpleAnswersAreLimitedPerChat(t *testing.T) {
	l := newTelegramLoop(t)
	l.bot.queue(startUpdate(1, 555, "a") + "," + startUpdate(2, 555, "b") + "," + startUpdate(3, 556, "c"))
	l.poll()
	if sent := l.bot.sent(); len(sent) != 2 || sent[0].Chat != "555" || sent[1].Chat != "556" {
		t.Fatalf("%+v", sent)
	}
	*l.clock = l.clock.Add(11 * time.Second)
	l.bot.queue(startUpdate(4, 555, "d"))
	l.poll()
	if sent := l.bot.sent(); len(sent) != 1 {
		t.Fatalf("%+v", sent)
	}
}

// A chat that can't be answered doesn't hold up the updates after it.
func TestAFailedAnswerDoesntStopTheLoop(t *testing.T) {
	l := newTelegramLoop(t)
	user := normalAccount(t, l.f, "ann@example.com")
	l.bot.sendStatus = 403
	l.bot.queue(startUpdate(1, 555, "hallo") + "," + startUpdate(2, 556, "/start "+l.code(user)))
	l.poll()
	if l.link(user).State != store.TelegramLinked {
		t.Fatal("the update after a failed answer wasn't handled")
	}
	if offset, err := l.s.TelegramOffset(t.Context(), *l.clock); err != nil || offset != 3 {
		t.Fatal(offset, err)
	}
}

// An admin saves a token for another bot while the loop polls the old one. Those
// updates mean nothing any more, and must not move the offset that just started
// over for the new bot.
func TestATokenSavedDuringAPollDropsThePollsUpdates(t *testing.T) {
	l := newTelegramLoop(t)
	user := normalAccount(t, l.f, "ann@example.com")
	l.bot.queue(startUpdate(41, 555, "hallo"))
	l.poll()
	stale := l.code(user)
	l.bot.queue(startUpdate(42, 555, "/start "+stale))
	l.bot.onPoll = func() {
		if _, err := l.s.SaveTelegramToken(t.Context(), "124:OTHER_TOKEN", notify.Bot{ID: 100, Username: "OtherBot"}, *l.clock); err != nil {
			t.Error(err)
		}
	}
	l.poll()
	if l.link(user).State != store.TelegramNotLinked {
		t.Fatal("an update of the old bot linked a chat")
	}
	if offset, err := l.s.TelegramOffset(t.Context(), *l.clock); err != nil || offset != 0 {
		t.Fatal("an update of the old bot moved the offset", offset, err)
	}
	l.bot.mu.Lock()
	l.bot.onPoll, l.bot.botID, l.bot.username, l.bot.offsets = nil, 100, "OtherBot", nil
	l.bot.mu.Unlock()
	l.poll()
	if len(l.bot.offsets) != 1 || l.bot.offsets[0] != nil {
		t.Fatal("the old offset went to the new bot", l.bot.offsets)
	}
}

func TestNoTokenMeansNoPoll(t *testing.T) {
	l := newTelegramLoop(t)
	setBotToken(t, l.s, "")
	if err := l.u.Poll(t.Context()); !errors.Is(err, errNoTelegramBot) {
		t.Fatal(err)
	}
	if len(l.bot.offsets) != 0 {
		t.Fatal("polled without a token")
	}
}

// Two web copies don't read updates at the same time.
func TestOneCopyReadsTheUpdates(t *testing.T) {
	l := newTelegramLoop(t)
	ran, err := l.s.WithTelegramUpdatesLock(t.Context(), func() error {
		other, err := l.s.WithTelegramUpdatesLock(t.Context(), func() error {
			t.Error("two copies read the updates")
			return nil
		})
		if err != nil || other {
			t.Error(other, err)
		}
		return nil
	})
	if err != nil || !ran {
		t.Fatal(ran, err)
	}
	if again, err := l.s.WithTelegramUpdatesLock(t.Context(), func() error { return nil }); err != nil || !again {
		t.Fatal("the lock wasn't released", again, err)
	}
}

func TestLinkCodeAndTestLimitsResetAfterAnHour(t *testing.T) {
	l := newTelegramLoop(t)
	user := normalAccount(t, l.f, "ann@example.com")
	ctx := t.Context()
	for range 20 {
		l.code(user)
	}
	if _, _, err := l.s.NewTelegramCode(ctx, user.ID, *l.clock); !errors.Is(err, store.ErrTelegramLimit) {
		t.Fatal(err)
	}
	*l.clock = l.clock.Add(61 * time.Minute)
	l.bot.queue(startUpdate(1, 555, "/start "+l.code(user)))
	l.poll()
	for range 3 {
		if _, err := l.s.TelegramTest(ctx, user.ID, *l.clock); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := l.s.TelegramTest(ctx, user.ID, *l.clock); !errors.Is(err, store.ErrTelegramLimit) {
		t.Fatal(err)
	}
	*l.clock = l.clock.Add(61 * time.Minute)
	if chat, err := l.s.TelegramTest(ctx, user.ID, *l.clock); err != nil || chat != 555 {
		t.Fatal(chat, err)
	}
}

func TestBotProductsNamesAFew(t *testing.T) {
	products := []store.AlertProduct{}
	for i := range 7 {
		products = append(products, store.AlertProduct{Query: fmt.Sprintf("p%d", i)})
	}
	if got := botProducts(i18n.NL, products); !strings.HasSuffix(got, "p4, en nog 2") {
		t.Fatal(got)
	}
	if got := botProducts(i18n.EN, products); !strings.HasSuffix(got, "p4, and 2 more") {
		t.Fatal(got)
	}
}

// The bot speaks the account's language, and a stranger's own Telegram language:
// English for en..., otherwise Dutch.
func TestTheBotSpeaksTheRightLanguage(t *testing.T) {
	l := newTelegramLoop(t)
	user := normalAccount(t, l.f, "ann@example.com")
	if err := l.s.SetLanguage(t.Context(), user.ID, i18n.EN); err != nil {
		t.Fatal(err)
	}
	l.product(user, "PS5", 30050)

	l.bot.queue(startUpdate(1, 555, "/start "+l.code(user)))
	l.poll()
	sent := l.bot.sent()
	if len(sent) != 2 || !strings.HasPrefix(sent[0].Text, "Linked.") || !strings.Contains(sent[0].Text, "PS5 (up to €300.50)") ||
		sent[0].Button != "Back to Marktplaats Monitor -> https://domein.nl/" || !strings.Contains(sent[1].Text, "This is what an alert looks like") || !strings.Contains(sent[1].Text, "€279") {
		t.Fatalf("%+v", sent)
	}
	// A chat with an account gets its language, whatever Telegram says.
	l.bot.queue(startUpdate(2, 555, "hallo"))
	l.poll()
	if sent = l.bot.sent(); len(sent) != 1 || !strings.HasPrefix(sent[0].Text, "I only send alerts") {
		t.Fatalf("%+v", sent)
	}
	*l.clock = l.clock.Add(time.Minute)
	l.bot.queue(startUpdate(3, 555, "/unlink"))
	l.poll()
	if sent = l.bot.sent(); len(sent) != 1 || !strings.HasPrefix(sent[0].Text, "Unlinked.") {
		t.Fatalf("%+v", sent)
	}
	// Now the chat has no account, so Telegram's language counts.
	for code, want := range map[string]string{"en-GB": "I only send alerts", "nl": "Ik stuur alleen meldingen", "de": "Ik stuur alleen meldingen", "": "Ik stuur alleen meldingen"} {
		*l.clock = l.clock.Add(time.Minute)
		l.bot.queue(fmt.Sprintf(`{"update_id":4,"message":{"text":"hi","chat":{"id":555,"type":"private"},"from":{"language_code":%q}}}`, code))
		l.poll()
		if sent = l.bot.sent(); len(sent) != 1 || !strings.HasPrefix(sent[0].Text, want) {
			t.Fatalf("%q: %+v", code, sent)
		}
	}
}

func TestParseCommand(t *testing.T) {
	for text, want := range map[string][2]string{
		"/start abc":       {"/start", "abc"},
		"/start@SomeBot x": {"/start", "x"},
		"/START":           {"/start", ""},
		"  /stop  ":        {"/stop", ""},
		"":                 {"", ""},
		"hallo daar":       {"hallo", "daar"},
	} {
		command, argument := parseCommand(text)
		if command != want[0] || argument != want[1] {
			t.Errorf("%q: %q %q", text, command, argument)
		}
	}
}
