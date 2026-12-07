package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"rsc.io/qr"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/store"
)

// qrMatrix is text as a QR code, one row of true (black) and false per line. The
// page draws it as an inline SVG: the CSP allows images only from this site, so
// the code can't come from an image service.
func qrMatrix(text string) ([][]bool, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return nil, err
	}
	matrix := make([][]bool, code.Size)
	for y := range matrix {
		matrix[y] = make([]bool, code.Size)
		for x := range matrix[y] {
			matrix[y][x] = code.Black(x, y)
		}
	}
	return matrix, nil
}

// registerTelegramRoutes adds the routes for an account's own Telegram chat. The
// shared bot token stays with the admins.
func registerTelegramRoutes(rt *routes, manager *monitor.Manager) {
	st := manager.Store
	// A clean-up (#107) tells the chat it unlinked, after its commit. Best
	// effort: the unlink holds either way.
	st.ChatUnlinked = func(ctx context.Context, chat store.UnlinkedChat) {
		t, err := manager.Telegram()
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		// The chat is no longer linked, so a refusal has nothing to block.
		if err := t.ForChat(chat.ID).SendPlain(ctx, i18n.T(chat.Lang, "telegram.bot.unlinked_secured", chat.Email)); err != nil {
			slog.Warn("telegram: unlink notice", "error", err)
		}
	}
	rt.user("GET /api/account/telegram", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		link, err := st.TelegramLink(r.Context(), account.ID)
		if err != nil {
			apiError(w, r, 500, i18n.E("telegram.link_error"))
			return
		}
		writeJSON(w, link)
	})
	rt.user("POST /api/account/telegram/link", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		if !emptyBody(w, r) {
			return
		}
		// The linked chat says yes to what the AI buyer spends (#93): a key
		// mustn't move it to someone else's Telegram. An agent acts as a
		// normal account, so ask the store what the account really is.
		if byAgent(r) {
			buyer, err := st.MayUseBuyer(r.Context(), account.ID)
			if err != nil {
				apiError(w, r, 500, i18n.E("telegram.link_error"))
				return
			}
			if buyer {
				apiError(w, r, http.StatusForbidden, i18n.E("telegram.link_browser_only"))
				return
			}
		}
		link, err := st.TelegramLink(r.Context(), account.ID)
		if err != nil {
			apiError(w, r, 500, i18n.E("telegram.link_error"))
			return
		}
		creds, err := st.Credentials()
		if err != nil {
			apiError(w, r, 500, i18n.E("telegram.link_error"))
			return
		}
		// A blocked account keeps its bot's name for the card, and can link again here.
		if link.Bot == "" || creds.Token == "" {
			apiError(w, r, 503, i18n.E("telegram.no_bot"))
			return
		}
		newCode := func(ctx context.Context, user string, now time.Time) (string, time.Time, error) {
			return st.NewTelegramCodeForSession(ctx, user, sessionHash(r), now)
		}
		if byAgent(r) {
			newCode = func(ctx context.Context, user string, now time.Time) (string, time.Time, error) {
				return st.NewTelegramCodeForAgent(ctx, user, agentCred(r), now)
			}
		}
		code, expires, err := newCode(r.Context(), account.ID, time.Now())
		if errors.Is(err, store.ErrTelegramLimit) {
			apiError(w, r, 429, err)
			return
		}
		if errors.Is(err, store.ErrTelegramBrowserOnly) {
			apiError(w, r, http.StatusForbidden, err)
			return
		}
		if errors.Is(err, store.ErrReauthNeeded) {
			// A linked chat can approve spending: the page asks proof first (#158).
			apiError(w, r, http.StatusForbidden, err)
			return
		}
		if errors.Is(err, store.ErrSessionEnded) || errors.Is(err, store.ErrAgentAccessEnded) {
			// A clean-up or revoke ended this session or key while the
			// request waited (#107, #158).
			apiError(w, r, http.StatusUnauthorized, err)
			return
		}
		if err != nil {
			apiError(w, r, 500, i18n.E("telegram.link_error"))
			return
		}
		url := "https://t.me/" + link.Bot + "?start=" + code
		matrix, err := qrMatrix(url)
		if err != nil {
			apiError(w, r, 500, i18n.E("telegram.link_error"))
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(201)
		// ttl_ms lets a browser with a wrong clock time the code from when it came in.
		writeJSON(w, map[string]any{"url": url, "qr": matrix, "expires_ms": expires.UnixMilli(), "ttl_ms": time.Until(expires).Milliseconds()})
	})
	rt.user("POST /api/account/telegram/unlink", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		if !emptyBody(w, r) {
			return
		}
		was, err := st.UnlinkTelegram(r.Context(), account.ID, time.Now())
		if err != nil {
			apiError(w, r, 500, i18n.E("telegram.link_error"))
			return
		}
		// The chat is told, so an unlink by someone else in the account is seen (#93).
		// Best effort: the unlink holds either way.
		if was != 0 {
			if t, err := manager.Telegram(); err == nil {
				err = t.ForChat(was).SendPlain(r.Context(), i18n.T(account.Language, "telegram.bot.unlinked_dashboard", account.Email))
				afterChatSend(r, st, was, err)
			}
		}
		writeJSON(w, map[string]string{"state": store.TelegramNotLinked})
	})
	rt.user("POST /api/account/telegram/test", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		if !emptyBody(w, r) {
			return
		}
		now := time.Now()
		chat, err := st.TelegramTest(r.Context(), account.ID, now)
		switch {
		case errors.Is(err, store.ErrNoTelegramChat):
			apiError(w, r, 409, err)
			return
		case errors.Is(err, store.ErrTelegramLimit):
			apiError(w, r, 429, err)
			return
		case err != nil:
			apiError(w, r, 500, i18n.E("telegram.test_failed"))
			return
		}
		t, err := manager.Telegram()
		if err != nil {
			apiError(w, r, 503, i18n.E("telegram.no_bot"))
			return
		}
		err = t.ForChat(chat).SendPlain(r.Context(), i18n.T(account.Language, "telegram.bot.test", account.Email))
		if status, failed := afterChatSend(r, st, chat, err); failed != nil {
			apiError(w, r, status, failed)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(202)
		writeJSON(w, map[string]string{"status": "sent"})
	})
}

// afterChatSend says how to answer when a message to an account's own chat failed
// with err, if it did. A 403 means the user blocked the bot, which the chat then
// records, so the account is told to link.
func afterChatSend(r *http.Request, st *store.Store, chat int64, err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	if refused, ok := errors.AsType[*notify.APIError](err); ok && refused.Code == http.StatusForbidden {
		if err := st.BlockTelegramChat(r.Context(), 0, chat, time.Now()); err != nil {
			return 500, i18n.E("telegram.test_failed")
		}
		return 409, store.ErrNoTelegramChat
	}
	return 502, i18n.E("telegram.test_refused")
}
