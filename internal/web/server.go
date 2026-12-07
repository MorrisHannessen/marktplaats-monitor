package web

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/store"
)

//go:embed static/*
var webFiles embed.FS

// webFile lists the embedded files anyone may fetch, signed in or not.
var webFile = map[string]bool{
	"/": true, "/style.css": true, "/noscript.css": true, "/app.js": true,
	"/favicon.ico": true, "/assets/icon.svg": true, "/assets/logo.svg": true, "/assets/apple-touch-icon.png": true,
	"/fonts/instrument-serif-latin.woff2": true, "/fonts/geist-variable.woff2": true,
}

// The app's own pages serve the app shell, signed in or not.
func init() {
	for page := range appPages {
		webFile[page] = true
	}
}

// AppHandler serves the app for the watches of manager's store. It keeps no
// state in memory, so several copies can run behind a load balancer. It reads
// APP_HOSTS and APP_TRUSTED_PROXIES (see docs/OPERATIONS.md).
func AppHandler(manager *monitor.Manager) http.Handler {
	front, err := frontFromEnv()
	if err != nil {
		panic(err)
	}
	gate := newAuthGate(manager.Store, front)
	rt := appRoutes(manager, gate)
	oauth := newOAuthServer(manager.Store, front)
	oauth.registerRoutes(rt)
	agents := mcpHandler(manager.Store, front, oauth, newMCPServer(rt, monitor.NewFleet(manager)))
	agentSignIn := agentHandler(gate)
	crossOrigin := http.NewCrossOriginProtection()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// The homepage frames its own app screens, so same-origin framing is allowed.
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "no-referrer")
		// No camera, microphone or location for anything on the site (#115).
		// No Cross-Origin-Opener-Policy: an AI app that opens the consent
		// page in a popup would lose its handle on it.
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; frame-src 'self'; frame-ancestors 'self'; base-uri 'none'; form-action 'none'")
		w.Header().Set("Cache-Control", "no-store")
		if !front.allowedHost(r.Host) {
			apiError(w, r, 403, i18n.E("web.host_not_allowed"))
			return
		}
		// AI agents come with a key instead of a session (mcp.go).
		if r.URL.Path == mcpPath {
			agents.ServeHTTP(w, r)
			return
		}
		// So do the OAuth endpoints they sign in with (oauth.go), and the code
		// sign-in that gets them a key (code_signin.go).
		if oauthPaths[r.URL.Path] {
			oauth.ServeHTTP(w, r)
			return
		}
		if agentPaths[r.URL.Path] {
			agentSignIn.ServeHTTP(w, r)
			return
		}
		// Every response carries the CSRF token of the browser's session, so
		// the page always has the current one.
		w.Header().Set("X-CSRF-Token", csrfToken(r))
		if account, signedIn := gate.session(r); signedIn {
			r = withAccount(r, account)
		}
		if status, err := rt.check(r); err != nil {
			apiError(w, r, status, err)
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS" {
			if crossOrigin.Check(r) != nil {
				apiError(w, r, 403, i18n.E("web.cross_origin"))
				return
			}
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(csrfToken(r))) != 1 {
				apiError(w, r, 403, i18n.E("web.page_outdated"))
				return
			}
			media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if media != "application/json" {
				apiError(w, r, 415, i18n.E("web.json_only"))
				return
			}
		}
		rt.mux.ServeHTTP(w, r)
	})
}

// appRoutes is every route of the app, with who may use it.
func appRoutes(manager *monitor.Manager, gate *authGate) *routes {
	st := manager.Store
	fleet := monitor.NewFleet(manager)
	files, _ := fs.Sub(webFiles, "static")
	static := http.FileServer(http.FS(files))
	rt := newRoutes()
	gate.restore = func(ctx context.Context, user string, now time.Time) (int, int, error) {
		return fleet.RestoreAccount(ctx, user, gate.front.site, now)
	}
	registerAuthRoutes(rt, gate)
	registerPasswordResetRoutes(rt, gate)
	registerSignupRoutes(rt, gate)
	registerCodeRoutes(rt, gate)
	registerContactRoutes(rt, gate)
	registerAccountPageRoutes(rt, gate)
	registerReauthRoutes(rt, gate)
	registerAdminRoutes(rt, gate)
	registerDealRulesRoutes(rt, gate)
	registerBuyRulesRoutes(rt, gate)
	registerSessionRoutes(rt, gate)
	registerNegotiationRoutes(rt, st)
	registerBuyerLimitRoutes(rt, st)
	registerWatchRoutes(rt, fleet)
	registerPriceCheckRoutes(rt, st)
	registerMessagingRoutes(rt, st, fleet)
	gate.aiModel = newAIModel(manager)
	registerAIRoutes(rt, manager, gate.aiModel)
	registerTelegramRoutes(rt, manager)
	registerAlertRoutes(rt, st)
	registerTrackRoute(rt, fleet)
	registerMCPKeyRoutes(rt, st)
	registerLLMsText(rt, gate.front)
	registerAgentsPage(rt, gate.front)
	rt.open("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if st.DB.Ping(r.Context()) != nil || st.Mongo.Ping(r.Context()) != nil {
			apiError(w, r, 503, errors.New("database unavailable"))
			return
		}
		writeJSON(w, map[string]string{"status": "ok"})
	})
	rt.admin("POST /api/resume", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		if err := st.Resume(); err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		writeJSON(w, map[string]string{"status": i18n.T(i18n.FromRequest(r), "web.resumed")})
	})
	rt.admin("PUT /api/telegram", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Token string `json:"token"`
		}
		if !readBody(w, r, &input) {
			return
		}
		account, _ := accountFrom(r)
		info, err := manager.SaveTelegram(r.Context(), input.Token, account)
		if errors.Is(err, monitor.ErrTelegramUnreachable) {
			apiError(w, r, 502, err)
			return
		}
		if err != nil {
			settingsError(w, r, err)
			return
		}
		writeJSON(w, info)
	})
	// The bot a pasted token belongs to, before it is saved.
	rt.admin("POST /api/telegram/check", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Token string `json:"token"`
		}
		if !readBody(w, r, &input) {
			return
		}
		bot, err := manager.CheckTelegram(r.Context(), input.Token)
		if errors.Is(err, monitor.ErrTelegramUnreachable) {
			apiError(w, r, 502, err)
			return
		}
		if err != nil {
			settingsError(w, r, err)
			return
		}
		writeJSON(w, map[string]string{"bot": bot.Username})
	})
	// Everything outside /api/ is open: /healthz and this handler, which only
	// serves embedded files and the app shell. A route outside /api/ must never
	// need a session.
	rt.open("GET /", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/en":
			http.Redirect(w, r, "/en/", http.StatusMovedPermanently)
		case strings.HasPrefix(r.URL.Path, "/api/"):
			// An API route that doesn't exist, signed in or not.
			apiError(w, r, 404, i18n.E("web.not_found"))
		case appPages[r.URL.Path]:
			servePage(w, r, gate.front)
		case webFile[r.URL.Path]:
			static.ServeHTTP(w, r)
		case strings.HasSuffix(r.URL.Path, "/") && appPages[strings.TrimSuffix(r.URL.Path, "/")]:
			to := strings.TrimSuffix(r.URL.Path, "/")
			if r.URL.RawQuery != "" {
				to += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, to, http.StatusPermanentRedirect)
		case strings.Contains(path.Base(r.URL.Path), "."):
			// A missing file (/.env, /app.js.map) doesn't cost a whole page.
			http.NotFound(w, r)
		default:
			// The app sees an address it doesn't know and shows its 404 page.
			serveNotFound(w, r)
		}
	})
	return rt
}

// csrfToken is the token a request that changes something must carry: a hash
// of the session cookie, which pages on other sites cannot read. Before
// sign-in it is the same for everyone; the cross-origin and JSON checks guard
// those requests. It needs no state, so any web copy accepts a token another
// one handed out.
func csrfToken(r *http.Request) string {
	value := ""
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		value = cookie.Value
	}
	return csrfFor(value)
}

func csrfFor(sessionCookieValue string) string {
	sum := sha256.Sum256([]byte("csrf\x00" + sessionCookieValue))
	return hex.EncodeToString(sum[:])
}

func readBody(w http.ResponseWriter, r *http.Request, value any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 65536)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		apiError(w, r, 400, i18n.E("web.json_invalid", err.Error()))
		return false
	}
	if decoder.Decode(new(any)) != io.EOF {
		apiError(w, r, 400, i18n.E("web.json_one"))
		return false
	}
	return true
}
func emptyBody(w http.ResponseWriter, r *http.Request) bool {
	var v struct{}
	return readBody(w, r, &v)
}
func settingsError(w http.ResponseWriter, r *http.Request, err error) {
	status := 400
	if errors.Is(err, monitor.ErrWatchNotFound) {
		status = 404
	}
	if errors.Is(err, store.ErrConflict) {
		status = 409
	}
	apiError(w, r, status, err)
}

// apiError writes err as {"error": text, "code": key}. An *i18n.Error is
// written in the request's language with its key as the code; any other error
// as it is, without a code.
func apiError(w http.ResponseWriter, r *http.Request, status int, err error) {
	lang := i18n.FromRequest(r)
	text, code := i18n.Message(lang, withNotes(lang, err))
	body := map[string]string{"error": text}
	if code != "" {
		body["code"] = code
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// withNotes returns err with the notes among the values of its *i18n.Error
// (a stop reason, see store.Note) written in lang.
func withNotes(lang i18n.Lang, err error) error {
	e, ok := errors.AsType[*i18n.Error](err)
	if !ok {
		return err
	}
	args := slices.Clone(e.Args)
	for i, arg := range args {
		if note, ok := arg.(store.Note); ok {
			args[i] = store.NoteText(lang, string(note))
		}
	}
	return i18n.E(e.Key, args...)
}

// runtimeIn writes the notes of a watch's status in lang: why its last
// check failed and why the scrapers stopped.
func runtimeIn(lang i18n.Lang, v monitor.RuntimeView) monitor.RuntimeView {
	v.LastError = store.NoteText(lang, v.LastError)
	v.BlockedReason = store.NoteText(lang, v.BlockedReason)
	v.LastActionError = store.NoteText(lang, v.LastActionError)
	return v
}

func dashboardIn(lang i18n.Lang, v monitor.DashboardView) monitor.DashboardView {
	for i := range v.Watches {
		v.Watches[i].Status = runtimeIn(lang, v.Watches[i].Status)
	}
	v.Shared.BlockedReason = store.NoteText(lang, v.Shared.BlockedReason)
	v.Shared.LastError = store.NoteText(lang, v.Shared.LastError)
	return v
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(value)
}
