package monitor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/scam"
	"marktplaats-monitor/internal/store"
)

const (
	// How many turns the chats get in one round. Then the sender looks again at
	// what is waiting, so a long queue can't keep a new alert for another chat
	// waiting, and doesn't go out on what it read a long time ago.
	senderPasses = 20
	// How long a chat waits after Telegram refuses a message to it (a 400). It may
	// be one bad alert, which is cancelled once it's stale.
	refusedChatWait = 5 * time.Minute
)

// errChatWaits means Telegram refused a message because of its chat, which now
// waits or counts as blocked. The other chats go on.
var errChatWaits = errors.New("this chat waits")

// Sender delivers the alerts the scrapers queue, each to the chat of its watch's
// account. Every web copy runs one; a copy locks each alert while it sends it, so
// none goes out twice.
type Sender struct {
	Store        *store.Store
	Pacer        *Pacer          // Shared with whatever else uses the bot.
	Notifier     notify.Notifier // Tests only; replaces the saved Telegram connection.
	TelegramBase string          // Tests only; replaces https://api.telegram.org.
	Logger       *slog.Logger
	Now          func() time.Time
	Sleep        func(context.Context, time.Duration) error
	// Interval is how often to look for alerts to send; five seconds by
	// default.
	Interval time.Duration
}

func (s *Sender) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Sender) sleep(ctx context.Context, d time.Duration) error {
	if s.Sleep != nil {
		return s.Sleep(ctx, d)
	}
	return marktplaats.WaitContext(ctx, d)
}

func (s *Sender) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

// buttonURL reports whether a listing's link can go in a URL button (#79):
// Telegram refuses a button with a link it doesn't like with a 400, which
// would hold up the chat's alerts. Anything else stays a link in the text.
func buttonURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	host := u.Hostname()
	return host == "marktplaats.nl" || strings.HasSuffix(host, ".marktplaats.nl")
}

func (s *Sender) pacer() *Pacer {
	if s.Pacer == nil {
		s.Pacer = &Pacer{Now: s.now, Sleep: s.sleep}
	}
	return s.Pacer
}

// Run sends alerts until ctx ends.
func (s *Sender) Run(ctx context.Context) {
	interval := s.Interval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	for ctx.Err() == nil {
		if err := s.SendDue(ctx); err != nil && ctx.Err() == nil {
			s.logger().Error("send alerts", "error", err)
		}
		if marktplaats.WaitContext(ctx, interval) != nil {
			return
		}
	}
}

// SendDue sends the pending alerts of every watch that has alerts turned on,
// unless another web copy is doing so: one copy at a time keeps Telegram's
// pacing. A refusal about one chat holds up that chat alone. When Telegram can't
// be reached or refuses everything it stops, and the alerts stay pending.
func (s *Sender) SendDue(ctx context.Context) error {
	_, err := s.Store.WithSenderLock(ctx, func() error { return s.sendDue(ctx) })
	return err
}

// chatQueue is what one chat gets this round. Its watches take turns, so one busy
// product doesn't hold up the others.
type chatQueue struct{ watches []*alertQueue }

func (s *Sender) sendDue(ctx context.Context) error {
	if paused, err := s.paused(ctx, s.Store); paused || err != nil {
		return err
	}
	err := s.sendAlerts(ctx)
	if ctx.Err() != nil {
		return err
	}
	// Then the AI buyer's questions and notices (#79), with the same pacing,
	// unless the alerts found Telegram unreachable.
	if paused, pausedErr := s.paused(ctx, s.Store); paused || pausedErr != nil {
		return errors.Join(err, pausedErr)
	}
	return errors.Join(err, s.sendBuyer(ctx))
}

// sendAlerts sends the alerts of one round.
func (s *Sender) sendAlerts(ctx context.Context) error {
	rows, err := s.Store.Queries.WatchesWithPendingAlerts(ctx, s.now())
	if err != nil || len(rows) == 0 {
		return err
	}
	notifier, err := s.chatNotifier()
	if err != nil || notifier == nil {
		return err
	}
	var errs []error
	chats := []*chatQueue{}
	byChat := map[int64]*chatQueue{}
	for _, row := range rows {
		watch := s.Store.ForWatch(row.WatchID)
		cfg, revision, err := watch.LoadSettings(config.Config{})
		if err == nil && revision == 0 {
			continue
		}
		var queue *alertQueue
		if err == nil {
			queue, err = s.open(ctx, watch, cfg, revision, row.ChatID, notifier(row.ChatID))
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("watch %s: %w", row.WatchID, err))
			continue
		}
		chat := byChat[row.ChatID]
		if chat == nil {
			chat = &chatQueue{}
			byChat[row.ChatID] = chat
			chats = append(chats, chat)
		}
		chat.watches = append(chat.watches, queue)
	}
	// One alert per chat per pass, so one busy chat doesn't hold up the others.
	for range senderPasses {
		more := chats[:0]
		for _, chat := range chats {
			hasMore, err := s.sendToChat(ctx, chat)
			var sendErr *store.SendError
			if errors.As(err, &sendErr) || ctx.Err() != nil {
				return errors.Join(append(errs, err)...)
			}
			if err != nil {
				errs = append(errs, err)
			}
			if hasMore {
				more = append(more, chat)
			}
		}
		if chats = more; len(chats) == 0 {
			break
		}
	}
	return errors.Join(errs...)
}

// sendToChat sends a chat one alert, from the next of its watches that has one,
// and reports whether that watch's turn comes again. A watch that fails doesn't
// hold up the others; Telegram refusing does.
func (s *Sender) sendToChat(ctx context.Context, chat *chatQueue) (bool, error) {
	var errs []error
	for len(chat.watches) > 0 {
		queue := chat.watches[0]
		chat.watches = chat.watches[1:]
		sent, err := s.next(ctx, queue)
		var sendErr *store.SendError
		switch {
		case errors.Is(err, errChatWaits):
			return false, errors.Join(errs...)
		case errors.As(err, &sendErr) || ctx.Err() != nil:
			return false, errors.Join(append(errs, err)...)
		case err != nil:
			errs = append(errs, fmt.Errorf("watch %s: %w", queue.watch.WatchID, err))
		case sent:
			chat.watches = append(chat.watches, queue)
			return true, errors.Join(errs...)
		}
	}
	return false, errors.Join(errs...)
}

// chatNotifier returns what sends to a chat, or nil without a bot: the alerts wait
// until an admin saves a token.
func (s *Sender) chatNotifier() (func(chat int64) notify.Notifier, error) {
	if s.Notifier != nil {
		return func(int64) notify.Notifier { return s.Notifier }, nil
	}
	creds, err := s.Store.Credentials()
	if err != nil {
		return nil, err
	}
	t, err := notify.NewTelegram(creds.Token)
	if err != nil {
		return nil, nil
	}
	if s.TelegramBase != "" {
		t.BaseURL = s.TelegramBase
	}
	return func(chat int64) notify.Notifier { return t.ForChat(chat) }, nil
}

// paused reports whether every chat waits, because Telegram couldn't be reached.
func (s *Sender) paused(ctx context.Context, st *store.Store) (bool, error) {
	retry, err := st.TelegramRetryAt(ctx)
	return retry.After(s.now()), err
}

// Flush sends all pending alerts of one watch with settings cfg at revision. It
// stops when the settings change. Revision 0 skips that check. A refused message
// is a *store.SendError.
func (s *Sender) Flush(ctx context.Context, watch *store.Store, cfg config.Config, revision int64, notifier notify.Notifier) error {
	if !cfg.Notifications.Enabled || notifier == nil {
		return nil
	}
	if paused, err := s.paused(ctx, watch); paused || err != nil {
		return err
	}
	queue, err := s.open(ctx, watch, cfg, revision, 0, notifier)
	if err != nil {
		return err
	}
	for {
		sent, err := s.next(ctx, queue)
		if err != nil || !sent {
			return err
		}
	}
}

// alertQueue is the pending alerts of one watch, cheapest first for a price-first
// watch, with what it takes to send them to one chat.
type alertQueue struct {
	watch    *store.Store
	cfg      config.Config
	revision int64
	chat     int64
	notifier notify.Notifier
	lang     i18n.Lang
	alerts   []store.Alert
	assessed map[string]deals.Deal
	// dryRun: the alerts get the Laat de AI bieden button (#79).
	dryRun bool
}

func (s *Sender) open(ctx context.Context, watch *store.Store, cfg config.Config, revision, chat int64, notifier notify.Notifier) (*alertQueue, error) {
	queue := &alertQueue{watch: watch, cfg: cfg, revision: revision, chat: chat, notifier: notifier, lang: i18n.Default}
	alerts, err := watch.PendingOrdered(cfg.Search.SmartDeals())
	if err != nil || len(alerts) == 0 {
		return queue, err
	}
	queue.alerts = alerts
	if queue.dryRun, err = watch.OffersDryRun(ctx); err != nil {
		return nil, err
	}
	// The alerts are in the language of the watch's account.
	if queue.lang, err = watch.WatchLanguage(ctx); err != nil {
		return nil, err
	}
	alerted := map[string]bool{}
	for _, a := range alerts {
		alerted[a.Product.ID] = true
	}
	if queue.assessed, err = assessAlerted(ctx, watch, cfg, alerted, queue.lang, s.now()); err != nil {
		return nil, err
	}
	return queue, nil
}

// assessAlerted judges a watch's deals, with the checks of the alerted
// listings, so an alert carries the comparable price and the scam risk. Manual
// watches are assessed too.
func assessAlerted(ctx context.Context, watch *store.Store, cfg config.Config, alerted map[string]bool, lang i18n.Lang, now time.Time) (map[string]deals.Deal, error) {
	list, _, err := watch.LoadDeals(ctx, watch.Queries, cfg, now)
	if err != nil {
		return nil, err
	}
	deals.AssessDeals(list, cfg, now, lang)
	// Scam scores need the checks, which are loaded for the alerted deals only.
	pick := []deals.Deal{}
	for _, d := range list {
		if alerted[d.Product.ID] {
			pick = append(pick, d)
		}
	}
	if err = watch.WithChecks(ctx, pick, lang); err != nil {
		return nil, err
	}
	assessed := make(map[string]deals.Deal, len(pick))
	for _, d := range pick {
		assessed[d.Product.ID] = d
	}
	return assessed, nil
}

// alertGone reports whether an alert no longer fits: too old, another search,
// another price, or no longer a deal by the watch's rules.
func alertGone(cfg config.Config, a store.Alert, d deals.Deal, now time.Time) bool {
	stale := now.Sub(time.UnixMilli(a.CreatedMS)) > time.Duration(cfg.Notifications.MaxAlertAgeMinutes)*time.Minute
	return stale || a.SearchKey != cfg.Search.Key() || !scam.SamePrice(a.Product.PriceCents, a.Current.PriceCents) || a.Product.PriceType != a.Current.PriceType || !deals.AlertMatches(cfg, a.Current) || cfg.Search.SmartDeals() && (!d.Facts.Eligible || d.Stale)
}

// alertReason is why an alert goes out, in lang.
func alertReason(cfg config.Config, event string, lang i18n.Lang) string {
	switch {
	case cfg.Search.SmartDeals():
		return i18n.T(lang, "alert.reason.at_or_below", i18n.Euro(lang, int64(*cfg.Notifications.MaxPrice)))
	case strings.HasPrefix(event, "drop:"):
		return i18n.T(lang, "alert.reason.drop")
	case strings.HasPrefix(event, "target:"):
		return i18n.T(lang, "alert.reason.target")
	}
	return i18n.T(lang, "alert.reason.new")
}

// alertRisk is the scam risk of an alert's listing: from its deal, or judged
// now for one the deal list doesn't hold.
func alertRisk(ctx context.Context, watch *store.Store, a store.Alert, d deals.Deal, lang i18n.Lang) (scam.ScamCheck, error) {
	if d.Product.ID != "" {
		return d.Scam, nil
	}
	listing, seller, ai, err := watch.Checks(ctx, a.Current)
	if err != nil {
		return scam.ScamCheck{}, err
	}
	return scam.AssessScam(a.Current, listing, seller, ai, nil, lang), nil
}

// next sends the next alert of the queue and reports whether there was one. An
// alert that no longer fits the settings, the price or the deal rules is cancelled
// instead. When the settings change meanwhile it empties the queue; the next round
// uses the new ones. After a refusal the alert stays pending, and the error is
// errChatWaits or a *store.SendError.
func (s *Sender) next(ctx context.Context, q *alertQueue) (bool, error) {
	cfg, lang := q.cfg, q.lang
	for len(q.alerts) > 0 {
		a := q.alerts[0]
		q.alerts = q.alerts[1:]
		d := q.assessed[a.Product.ID]
		if alertGone(cfg, a, d, s.now()) {
			if err := q.watch.Finish(a.EventID, "cancelled"); err != nil {
				return false, err
			}
			continue
		}
		label := alertReason(cfg, a.EventID, lang)
		var facts []string
		risk, err := alertRisk(ctx, q.watch, a, d, lang)
		if err != nil {
			return false, err
		}
		if cfg.Search.SmartDeals() {
			model := []string{d.Facts.Model, d.Facts.Edition, d.Facts.Storage}
			for i, part := range model {
				if part == "Not specified" {
					model[i] = i18n.T(lang, "alert.fact.unspecified")
				}
			}
			facts = append(facts, i18n.T(lang, "alert.fact.model", strings.Join(model, " · ")))
			if len(d.Facts.Extras) > 0 {
				facts = append(facts, i18n.T(lang, "alert.fact.mentions", strings.Join(d.Facts.Extras, ", ")))
			}
			if len(d.Facts.Warnings) > 0 {
				facts = append(facts, i18n.T(lang, "alert.fact.check", strings.Join(d.Facts.Warnings, "; ")))
			}
			facts = append(facts, i18n.T(lang, "alert.caveat"))
		}
		text := notify.AlertHTML(lang, cfg.Search.Query, label, a.Current, d.MedianCents, facts, risk)
		send := func() error { return q.notifier.Send(ctx, text) }
		if buttons, ok := q.notifier.(notify.ButtonSender); ok && q.dryRun && a.ID != "" {
			// As drawn: the button, and the link to the listing as one too.
			text = notify.AlertBodyHTML(lang, cfg.Search.Query, label, a.Current, d.MedianCents, facts, risk)
			rows := [][]notify.Button{{{Text: i18n.T(lang, "alert.ai_bid"), Data: notify.AlertData(a.ID)}}}
			if buttonURL(a.Current.URL) {
				rows = append(rows, []notify.Button{{Text: i18n.T(lang, "alert.view"), URL: a.Current.URL}})
			} else {
				text = notify.AlertHTML(lang, cfg.Search.Query, label, a.Current, d.MedianCents, facts, risk)
			}
			send = func() error { return buttons.SendWithButtons(ctx, text, rows) }
		}
		if err := s.pacer().Wait(ctx, q.chat); err != nil {
			return false, err
		}
		sent, err := q.watch.SendAlert(ctx, a.EventID, q.revision, send)
		if errors.Is(err, store.ErrSettingsChanged) {
			q.alerts = nil
			return false, nil
		}
		var sendErr *store.SendError
		if errors.As(err, &sendErr) && ctx.Err() == nil {
			return false, s.refused(ctx, q, err)
		}
		if err != nil {
			return false, err
		}
		if sent {
			return true, nil
		}
		// Another web copy sends it.
	}
	return false, nil
}

// refused deals with a message that didn't go out. Telegram says whether it's
// about the chat: a 403 means the user blocked the bot, and a 429 or a 400 makes
// that chat wait. Anything else, a bad token or an outage, says nothing about one
// chat, so every chat waits and it returns err.
func (s *Sender) refused(ctx context.Context, q *alertQueue, err error) error {
	now := s.now()
	waits := func(dbErr error) error {
		if dbErr != nil {
			return dbErr
		}
		return errChatWaits
	}
	refused, ok := errors.AsType[*notify.APIError](err)
	switch {
	case ok && refused.Code == http.StatusForbidden:
		s.logger().Info("a user blocked the bot: their alerts stop", "watch", q.watch.WatchID)
		return waits(q.watch.BlockTelegramChat(ctx, 0, q.chat, now))
	case ok && refused.Code == http.StatusTooManyRequests:
		s.logger().Warn("Telegram asked a chat to wait", "watch", q.watch.WatchID, "wait", refused.RetryAfter)
		return waits(q.watch.DelayTelegramChat(ctx, q.chat, now.Add(refused.RetryAfter)))
	case ok && refused.Code == http.StatusBadRequest:
		s.logger().Warn("Telegram refused an alert", "watch", q.watch.WatchID, "description", refused.Description)
		return waits(q.watch.DelayTelegramChat(ctx, q.chat, now.Add(refusedChatWait)))
	}
	delay := 5 * time.Minute
	if requestErr, ok := errors.AsType[*marktplaats.RequestError](err); ok {
		delay = max(delay, requestErr.RetryAfter)
	}
	if dbErr := q.watch.TelegramDelay(now.Add(delay)); dbErr != nil {
		return errors.Join(err, dbErr)
	}
	return err
}
