package web

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// Signing in or up with a code from the email (#33, store/code_signin.go).
//
//   - /agent/sign-up and /agent/confirm: an AI agent such as Claude Code makes
//     the user's account, or signs in to it, and gets a key for /mcp. The user
//     never opens the site: the agent reads the code from their mail or asks
//     for it. AppHandler sends these here before its session, CSRF and JSON
//     checks: they hold no cookie, and a page on another site gets 403.
//   - /api/code/start and /api/code/verify: the same on the sign-in page,
//     which Claude and ChatGPT open for their OAuth sign-in; it signs this
//     browser in.
//
// Both need the user to agree to the terms (accepted_terms), and both have
// the limits of sign-up.
var agentPaths = map[string]bool{"/agent/sign-up": true, "/agent/confirm": true}

var errTermsNeeded = i18n.E("code.terms")

// knownAgents are the agents the email names, by what their name holds.
// Anyone can send any name, and the email goes to someone who may have an
// account, so it never shows text of the sender's choosing: an unknown name
// is just "een AI-agent". Longer names come first.
var knownAgents = []struct{ match, name string }{
	{"claude code", "Claude Code"}, {"claude", "Claude"}, {"codex", "Codex"}, {"chatgpt", "ChatGPT"},
	{"cursor", "Cursor"}, {"vs code", "VS Code"}, {"vscode", "VS Code"}, {"copilot", "GitHub Copilot"},
	{"gemini", "Gemini"}, {"windsurf", "Windsurf"}, {"zed", "Zed"},
}

// agentName is the name of a known agent in raw, or "".
func agentName(raw string) string {
	lower := strings.ToLower(raw)
	for _, agent := range knownAgents {
		if strings.Contains(lower, agent.match) {
			return agent.name
		}
	}
	return ""
}

// networkKey is the network a client is in, for the limit on wrong codes: its
// IPv4 /24 or IPv6 /48, which one person or company usually has whole.
func networkKey(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	bits := 48
	if addr.Unmap().Is4() {
		addr, bits = addr.Unmap(), 24
	}
	prefix, _ := addr.Prefix(bits)
	return prefix.String()
}

// maskEmail is an address as an answer may show it: j•••@gmail.com.
func maskEmail(email string) string { return store.MaskEmail(email) }

// codeStart checks a request for a code and sends it. ok is false when the
// request is answered.
func (a *authGate) codeStart(w http.ResponseWriter, r *http.Request, email string, terms bool, lang i18n.Lang, agent string, web bool) bool {
	start := time.Now()
	email = strings.TrimSpace(email)
	if !a.mailOK(w, r) {
		return false
	}
	if !store.ValidEmail(email) {
		apiError(w, r, 400, i18n.E("account.email_invalid"))
		return false
	}
	if !terms {
		apiError(w, r, 400, errTermsNeeded)
		return false
	}
	allowed, err := a.signupAllowed(r, a.front.clientIP(r), start)
	if err != nil {
		apiError(w, r, 500, i18n.E("web.something_wrong"))
		return false
	}
	if !allowed {
		w.Header().Set("Retry-After", "3600")
		apiError(w, r, 429, i18n.E("web.signup_limit"))
		return false
	}
	// Every address gets a code of the public group, also an existing
	// account's. After the checks, so only a request that would email
	// counts a refusal; before the address is looked up.
	if !a.mailBudgetOK(w, r, store.MailPublic) {
		return false
	}
	err = a.store.StartCodeSignIn(r.Context(), store.CodeStart{Email: email, Lang: lang, Agent: agent, Web: web, Network: networkKey(a.front.clientIP(r))}, start)
	// The same time for an address with an account as for one without.
	time.Sleep(time.Until(start.Add(signupAnswerTime)))
	if err != nil {
		a.codeError(w, r, err)
		return false
	}
	return true
}

// codeError answers an error of VerifyCodeSignIn.
func (a *authGate) codeError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrAccountBlocked):
		apiError(w, r, http.StatusForbidden, err)
	case errors.Is(err, store.ErrAccountDeleted):
		apiError(w, r, http.StatusConflict, i18n.E("code.deleted"))
	case errors.Is(err, store.ErrAdminCode):
		apiError(w, r, http.StatusForbidden, err)
	case errors.Is(err, store.ErrCodeLocked):
		apiError(w, r, http.StatusTooManyRequests, err)
	case errors.Is(err, store.ErrCodeTriesUsed):
		// Refused before any check: not a failed sign-in.
		apiError(w, r, http.StatusGone, err)
	case errors.Is(err, errMCPKeyLimit):
		apiError(w, r, http.StatusConflict, err)
	case errors.Is(err, store.ErrCodeDayLimit):
		w.Header().Set("Retry-After", "86400")
		apiError(w, r, http.StatusTooManyRequests, err)
	default:
		a.signupError(w, r, err)
	}
}

func registerCodeRoutes(rt *routes, a *authGate) {
	rt.open("POST /api/code/start", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Email         string `json:"email"`
			AcceptedTerms bool   `json:"accepted_terms"`
		}
		if !readBody(w, r, &in) || !a.codeStart(w, r, in.Email, in.AcceptedTerms, i18n.FromRequest(r), "", true) {
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusAccepted)
		writeJSON(w, map[string]string{"email": strings.TrimSpace(in.Email)})
	})
	rt.open("POST /api/code/verify", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Email string `json:"email"`
			Code  string `json:"code"`
		}
		if !a.mailOK(w, r) || !readBody(w, r, &in) || a.lockedOut(w, r) {
			return
		}
		token, next, err := newSession()
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		done, err := a.store.VerifyCodeSignIn(r.Context(), in.Email, in.Code, networkKey(a.front.clientIP(r)), store.CodeSession(next), time.Now())
		if err != nil {
			a.codeError(w, r, err)
			return
		}
		slog.Info("signed in with a code", "user_id", done.User, "new", done.New)
		a.useSession(w, r, token)
		a.knownNetwork(r, done.Email)
		writeJSON(w, a.view(r))
	})
}

// agentHandler serves /agent/sign-up and /agent/confirm.
func agentHandler(a *authGate) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.front.fromAgentOrUs(r) {
			apiError(w, r, http.StatusForbidden, i18n.E("web.cross_origin"))
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			apiError(w, r, http.StatusMethodNotAllowed, i18n.E("web.not_found"))
			return
		}
		if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media != "application/json" {
			apiError(w, r, 415, i18n.E("web.json_only"))
			return
		}
		var in struct {
			Email         string `json:"email"`
			AcceptedTerms bool   `json:"accepted_terms"`
			Code          string `json:"code"`
			Language      string `json:"language"`
			Agent         string `json:"agent"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&in); err != nil {
			apiError(w, r, 400, i18n.E("web.json_invalid", err.Error()))
			return
		}
		// The language the agent asks for: the email's and the answer's.
		if lang, ok := i18n.Parse(in.Language); ok {
			r.Header.Del("Accept-Language")
			r = i18n.WithAccountLanguage(r, lang)
		}
		lang := i18n.FromRequest(r)
		switch r.URL.Path {
		case "/agent/sign-up":
			if !a.codeStart(w, r, in.Email, in.AcceptedTerms, lang, agentName(in.Agent), false) {
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusAccepted)
			writeJSON(w, map[string]any{
				"status": "sent", "email": maskEmail(strings.TrimSpace(in.Email)), "expires_in": int(store.SignupLifetime / time.Second),
				"message": i18n.T(lang, "code.sent", maskEmail(strings.TrimSpace(in.Email))),
				"next":    `Read the 6-digit code from the user's email (the subject starts with it: "… is je code voor Marktplaats Monitor" or "… is your Marktplaats Monitor code") or ask the user for it, then POST /agent/confirm with {"email", "code"}.`,
			})
		case "/agent/confirm":
			if !a.mailOK(w, r) || a.lockedOut(w, r) {
				return
			}
			key, err := newMCPKey()
			if err != nil {
				apiError(w, r, 500, i18n.E("web.something_wrong"))
				return
			}
			now := time.Now()
			done, err := a.store.VerifyCodeSignIn(r.Context(), in.Email, in.Code, networkKey(a.front.clientIP(r)), func(ctx context.Context, q *db.Queries, user string) error {
				n, err := q.CountMCPKeys(ctx, user)
				if err != nil {
					return err
				}
				if n >= mcpKeysMax {
					return errMCPKeyLimit
				}
				_, err = q.CreateMCPKey(ctx, db.CreateMCPKeyParams{UserID: user, TokenHash: hashToken(key), Hint: key[len(key)-4:], CreatedAt: now})
				return err
			}, now)
			if err != nil {
				a.codeError(w, r, err)
				return
			}
			slog.Info("agent signed in with a code", "user_id", done.User, "new", done.New)
			a.knownNetwork(r, done.Email)
			text := "code.signed_in"
			if done.New {
				text = "code.made"
			}
			endpoint := a.front.origin(r) + mcpPath
			writeJSON(w, map[string]any{
				"key": key, "mcp_url": endpoint, "new_account": done.New,
				"message": i18n.T(lang, text, key[len(key)-4:]),
				"setup":   agentSetup(endpoint, key),
				"next":    "Add the MCP server with the key in your settings (setup has the line for common agents) and reconnect. Don't show the full key to the user; it is shown only once.",
			})
		default:
			http.NotFound(w, r)
		}
	})
}

// agentSetup is how common agents add /mcp with a key, as /koppelen shows it.
func agentSetup(endpoint, key string) map[string]string {
	auth := "Bearer " + key
	cursor, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"marktplaats-monitor": map[string]any{"url": endpoint, "headers": map[string]string{"Authorization": auth}}}})
	vscode, _ := json.Marshal(map[string]any{"name": "marktplaats-monitor", "type": "http", "url": endpoint, "headers": map[string]string{"Authorization": auth}})
	return map[string]string{
		"claude_code": `claude mcp add --transport http marktplaats-monitor ` + endpoint + ` --header "Authorization: ` + auth + `"`,
		"codex":       "[mcp_servers.marktplaats-monitor]\nurl = \"" + endpoint + "\"\nhttp_headers = { \"Authorization\" = \"" + auth + "\" }",
		"cursor":      string(cursor),
		"vscode":      "code --add-mcp '" + string(vscode) + "'",
		"header":      "Authorization: " + auth,
	}
}
