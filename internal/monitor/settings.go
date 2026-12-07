// Package monitor is the watches as the web app manages them: their settings,
// status and "check now", and the sender that delivers their alerts. It keeps
// nothing in memory; every call reads Postgres, so several web copies can
// serve the same watches. The scrapers (internal/scraper) do the checks.
package monitor

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/scam"
	"marktplaats-monitor/internal/store"
)

type SettingsView struct {
	ID       string             `json:"id"`
	Config   config.Config      `json:"config"`
	Revision int64              `json:"revision"`
	Telegram store.TelegramInfo `json:"telegram"`
}

// WatchState is where a watch is in its cycle. The API reports it as "state",
// so the dashboard and other API clients don't work it out from the flags.
type WatchState string

const (
	// WatchPaused: the watch is off, and no check is running.
	WatchPaused WatchState = "paused"
	// WatchStopped: the scrapers are blocked (see blocked_reason) until an admin resumes them.
	WatchStopped WatchState = "stopped"
	// WatchChecking: a scraper is checking the watch now, also when it is paused ("check now").
	WatchChecking WatchState = "checking"
	// WatchQueued: a check is due or was asked for; the next free scraper takes it.
	WatchQueued WatchState = "queued"
	// WatchWaiting: the watch is on, and its next check is at next_poll_ms.
	WatchWaiting WatchState = "waiting"
)

// watchState is the state of a watch that is on (enabled) or off, with status st, at now.
func watchState(enabled bool, st store.Status, now time.Time) WatchState {
	switch {
	case !enabled && !st.Checking:
		return WatchPaused
	case st.BlockedReason != "":
		return WatchStopped
	case st.Checking:
		return WatchChecking
	case st.CheckRequested || st.NextPollMS <= now.UnixMilli():
		return WatchQueued
	}
	return WatchWaiting
}

type RuntimeView struct {
	store.Status
	State                WatchState              `json:"state"`
	MonitorEnabled       bool                    `json:"monitor_enabled"`
	NotificationsEnabled bool                    `json:"notifications_enabled"`
	Busy                 bool                    `json:"busy"`
	LastResult           *store.CollectionResult `json:"last_result"`
	LastActionError      string                  `json:"last_action_error"`
	Revision             int64                   `json:"revision"`
}

// Manager is one watch.
type Manager struct {
	Store        *store.Store
	Judge        scam.ScamJudge // Optional; the AI card and the scam test use it.
	TelegramBase string         // Tests only; replaces https://api.telegram.org.
}

// NewManager returns the manager of the store's watch, if it has one. The web
// app's has none: it stands for what all watches share (see Fleet).
func NewManager(st *store.Store) (*Manager, error) {
	if _, err := st.Credentials(); err != nil {
		return nil, err
	}
	return &Manager{Store: st}, nil
}

// View returns the watch's settings.
func (m *Manager) View() (SettingsView, error) {
	cfg, revision, err := m.Store.LoadSettings(config.Config{})
	if err != nil {
		return SettingsView{}, err
	}
	if revision == 0 {
		return SettingsView{}, ErrWatchNotFound
	}
	ready, err := m.Store.Queries.WatchHasAlertChat(context.Background(), m.Store.WatchID)
	if err != nil {
		return SettingsView{}, err
	}
	return SettingsView{m.Store.WatchID, cfg, revision, store.TelegramInfo{Ready: ready}}, nil
}

// errNoTelegram is shown on a watch that should send alerts while its account has
// no chat to send them to.
var errNoTelegram = store.NoteOf(i18n.E("watch.no_telegram"))

func (m *Manager) Status() (RuntimeView, error) {
	view, err := m.View()
	if err != nil {
		return RuntimeView{}, err
	}
	shared, err := m.Store.SharedStatus()
	if err != nil {
		return RuntimeView{}, err
	}
	return m.runtime(view, shared)
}

// runtime is the status of the watch with the settings in view.
func (m *Manager) runtime(view SettingsView, shared store.SharedStatus) (RuntimeView, error) {
	st, err := m.Store.StatusWith(shared)
	if err != nil {
		return RuntimeView{}, err
	}
	out := RuntimeView{st, watchState(view.Config.Monitor.Enabled, st, time.Now()), view.Config.Monitor.Enabled, view.Config.Notifications.Enabled, st.Checking, st.LastResult, "", view.Revision}
	if view.Config.Notifications.Enabled && !view.Telegram.Ready {
		out.LastActionError = errNoTelegram
	}
	return out, nil
}

// active reports ErrWatchNotFound for an archived watch.
func (m *Manager) active(ctx context.Context) error {
	_, archived, found, err := m.Store.WatchOwner(ctx, m.Store.WatchID)
	if err != nil {
		return err
	}
	if !found || archived {
		return ErrWatchNotFound
	}
	return nil
}

// Update saves new settings at revision. A check that runs meanwhile is
// thrown away by its scraper, and a requested one is cancelled.
func (m *Manager) Update(cfg config.Config, revision int64) (SettingsView, error) {
	if err := cfg.Validate(); err != nil {
		return SettingsView{}, err
	}
	if err := m.active(context.Background()); err != nil {
		return SettingsView{}, err
	}
	if _, err := m.Store.SaveSettings(cfg, revision); err != nil {
		return SettingsView{}, err
	}
	return m.View()
}

// ErrTelegramUnreachable means Telegram couldn't say whether a token works.
var ErrTelegramUnreachable = i18n.E("telegram.unreachable")

// SaveTelegram saves the shared bot's token, or tries the current one again when
// token is empty, and returns what account may see of the result. It asks Telegram
// which bot the token belongs to and refuses one Telegram doesn't know. A token for
// another bot removes every link (see store.SaveTelegramToken).
func (m *Manager) SaveTelegram(ctx context.Context, token string, account store.Account) (store.TelegramInfo, error) {
	creds, err := m.Store.Credentials()
	if err != nil {
		return store.TelegramInfo{}, err
	}
	if token = strings.TrimSpace(token); token != "" {
		creds.Token = token
	}
	bot, err := m.CheckTelegram(ctx, creds.Token)
	if err != nil {
		return store.TelegramInfo{}, err
	}
	changed, err := m.Store.SaveTelegramToken(ctx, creds.Token, bot, time.Now())
	if err != nil {
		return store.TelegramInfo{}, err
	}
	if changed {
		slog.Warn("the new Telegram token belongs to another bot: every chat has to link again", "bot", bot.Username)
	}
	return m.Store.TelegramInfoFor(ctx, account)
}

// CheckTelegram asks Telegram which bot a token belongs to, and saves nothing.
// The Telegram-bot page (Profiel → Koppelingen) shows the bot as soon as a token is pasted.
func (m *Manager) CheckTelegram(ctx context.Context, token string) (notify.Bot, error) {
	t, err := notify.NewTelegram(strings.TrimSpace(token))
	if err != nil {
		return notify.Bot{}, err
	}
	if m.TelegramBase != "" {
		t.BaseURL = m.TelegramBase
	}
	bot, err := t.GetMe(ctx)
	if refused, ok := errors.AsType[*notify.APIError](err); ok && (refused.Code == http.StatusUnauthorized || refused.Code == http.StatusNotFound) {
		return notify.Bot{}, i18n.E("telegram.token_refused")
	}
	if err != nil {
		return notify.Bot{}, ErrTelegramUnreachable
	}
	return bot, nil
}

// Telegram returns the shared bot; ForChat points it at a chat.
func (m *Manager) Telegram() (*notify.Telegram, error) {
	c, err := m.Store.Credentials()
	if err != nil {
		return nil, err
	}
	t, err := notify.NewTelegram(c.Token)
	if err == nil && m.TelegramBase != "" {
		t.BaseURL = m.TelegramBase
	}
	return t, err
}

// RequestCheck asks the scrapers to check this watch next, also when it is
// paused, once its cooldown has passed.
func (m *Manager) RequestCheck() error {
	st, err := m.Status()
	if err != nil {
		return err
	}
	if st.BlockedReason != "" {
		return i18n.E("watch.stopped", store.Note(st.BlockedReason))
	}
	if st.Busy {
		return i18n.E("watch.check_running")
	}
	if st.CheckRequested {
		return store.ErrCheckQueued
	}
	// A product that is on and was never checked is in the line already, due
	// since it was made: "Check now" would only let it jump that line, which a
	// swap followed by Check now would do every time (#105).
	if st.MonitorEnabled && st.LastSuccessMS == 0 && st.LastError == "" && st.Failures == 0 {
		return store.ErrCheckQueued
	}
	if remaining := time.Until(time.UnixMilli(st.NextPollMS)); remaining > 0 {
		return i18n.E("watch.cooldown", int(remaining.Seconds())+1)
	}
	return m.Store.RequestCheck(context.Background())
}
