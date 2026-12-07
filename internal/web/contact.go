package web

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/mail"
	"marktplaats-monitor/internal/store"
)

// The question form on the homepage ("Nog vragen?"): a visitor's message
// becomes an email to CONTACT_EMAIL, sent from the outbox like every email,
// with the visitor's address as its Reply-To so we answer from our own inbox.
// The route is open, and keeps the cross-origin, CSRF and JSON checks every
// POST has.
const (
	// contactsPerHour is how many messages one client IP may send in an hour.
	contactsPerHour = 5
	// A message is contactMin to contactMax characters, after trimming.
	contactMin = 10
	contactMax = 4000
)

// contactOK answers 503 mail.off while the form can't send: email is off, or
// CONTACT_EMAIL isn't set. ok is false when the request is answered.
func (a *authGate) contactOK(w http.ResponseWriter, r *http.Request) bool {
	if !a.mailOK(w, r) {
		return false
	}
	if a.front.contact == "" {
		apiError(w, r, http.StatusServiceUnavailable, store.ErrMailOff)
		return false
	}
	return true
}

// contactSender is the signed-in account that writes, or "": a signed-in
// account has its own messages a day, so strangers can't shut it out (#109).
func (a *authGate) contactSender(r *http.Request) string {
	if account, ok := a.session(r); ok {
		return account.ID
	}
	return ""
}

// contactAllowed limits each client to contactsPerHour messages an hour, and
// its IPv6 /48 to wideFactor times as many.
func (a *authGate) contactAllowed(r *http.Request, now time.Time) (bool, error) {
	allowed := true
	for _, c := range limitKeys(a.front.clientIP(r), contactsPerHour) {
		n, err := a.store.Queries.CountContactRequest(r.Context(), db.CountContactRequestParams{Ip: c.key, Now: &now, WindowStart: timePtr(now.Add(-time.Hour))})
		if err != nil {
			return false, err
		}
		allowed = allowed && n <= int32(c.max)
	}
	return allowed, nil
}

// contactText is a message as it is measured and sent: one kind of line
// break, no NUL (Postgres refuses it in text), no space around it.
func contactText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, "\x00", "")
	return strings.TrimSpace(s)
}

// contactSent is the answer to a message that was queued, or that looked like
// a bot's.
func contactSent(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, map[string]bool{"ok": true})
}

func registerContactRoutes(rt *routes, a *authGate) {
	// 202 {"ok":true} once the message waits in the outbox; 400 for a wrong
	// address or a message too short or long, 429 after contactsPerHour an
	// hour or store.ContactsPerDay from signed-out visitors, 503 mail.off while email is off or CONTACT_EMAIL isn't set.
	rt.open("POST /api/contact", func(w http.ResponseWriter, r *http.Request) {
		now := time.Now()
		var in struct {
			Email   string `json:"email"`
			Message string `json:"message"`
			// A field people don't see. Filled in, it was a bot: it gets the
			// answer a message gets, and nothing is sent.
			Website string `json:"website"`
		}
		if !a.contactOK(w, r) || !readBody(w, r, &in) {
			return
		}
		if in.Website != "" {
			contactSent(w)
			return
		}
		in.Email = strings.TrimSpace(in.Email)
		// Also a plain address as the provider reads it: it becomes the Reply-To.
		if !store.ValidEmail(in.Email) || !mail.PlainAddress(in.Email) {
			apiError(w, r, 400, i18n.E("contact.email_invalid"))
			return
		}
		in.Message = contactText(in.Message)
		switch n := utf8.RuneCountInString(in.Message); {
		case n < contactMin:
			apiError(w, r, 400, i18n.E("contact.message_short", contactMin))
			return
		case n > contactMax:
			apiError(w, r, 400, i18n.E("contact.message_long", contactMax))
			return
		}
		sender := a.contactSender(r)
		busy, err := a.store.ContactBusy(r.Context(), sender, now)
		if err != nil {
			slog.Error("contact message", "error", err)
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		if busy {
			// No IP gets counted for it; the contact page still has our address.
			slog.Warn("contact message refused: the day's messages are used up", "per_day", store.ContactsPerDay)
			w.Header().Set("Retry-After", "3600")
			apiError(w, r, 429, i18n.E("contact.busy"))
			return
		}
		allowed, err := a.contactAllowed(r, now)
		if err != nil {
			slog.Error("contact message", "error", err)
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		if !allowed {
			w.Header().Set("Retry-After", "3600")
			apiError(w, r, 429, i18n.E("contact.limit"))
			return
		}
		if !a.mailBudgetOK(w, r, store.MailPublic) {
			return
		}
		lang := i18n.FromRequest(r)
		err = a.store.QueueContactFor(r.Context(), a.front.contact, in.Email, sender, lang, in.Message, now)
		if errors.Is(err, store.ErrContactBusy) {
			slog.Warn("contact message refused: the day's messages are used up", "per_day", store.ContactsPerDay)
			w.Header().Set("Retry-After", "3600")
			apiError(w, r, 429, err)
			return
		}
		if errors.Is(err, store.ErrMailOff) {
			apiError(w, r, http.StatusServiceUnavailable, err)
			return
		}
		if errors.Is(err, store.ErrMailBudget) {
			mailBudgetFull(w, r)
			return
		}
		if err != nil {
			slog.Error("contact message", "error", err)
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		// Only that one came, in which language; never the address or the text.
		slog.Info("contact message queued", "language", string(lang))
		contactSent(w)
	})
}
