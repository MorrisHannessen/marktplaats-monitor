package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/store"
)

type accountOAuth struct {
	store                                                      *store.Store
	client                                                     *http.Client
	clientID, clientSecret, redirect, scope, authBase, apiBase string
}
type accountTokens struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	Type    string `json:"token_type"`
	Expires int64  `json:"expires_in"`
}

func newAccountOAuth(s *store.Store) *accountOAuth {
	return &accountOAuth{store: s, client: marktplaats.NewHTTPClient(), clientID: os.Getenv("MARKTPLAATS_CLIENT_ID"), clientSecret: os.Getenv("MARKTPLAATS_CLIENT_SECRET"), redirect: os.Getenv("MARKTPLAATS_REDIRECT_URI"), scope: os.Getenv("MARKTPLAATS_SCOPE"), authBase: "https://auth.marktplaats.nl", apiBase: "https://api.marktplaats.nl"}
}
func (a *accountOAuth) configured() bool {
	u, err := url.Parse(a.redirect)
	return err == nil && u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1") && u.Path == "/api/marktplaats/callback" && u.RawQuery == "" && u.Fragment == "" && u.User == nil && a.clientID != "" && a.clientSecret != ""
}
func (a *accountOAuth) seal(t accountTokens) ([]byte, error) {
	b, err := json.Marshal(t)
	if err != nil {
		return nil, err
	}
	return a.store.Keys.Seal(store.PlaceMarktplaatsTokens, b)
}

// unseal opens the stored tokens. Tokens from before the app key don't open, and
// the page then asks to connect again.
func (a *accountOAuth) unseal(b []byte) (accountTokens, error) {
	var t accountTokens
	plain, err := a.store.Keys.Open(store.PlaceMarktplaatsTokens, b)
	if err != nil {
		return t, errors.New("reconnect your Marktplaats account")
	}
	err = json.Unmarshal(plain, &t)
	return t, err
}
func (a *accountOAuth) exchange(ctx context.Context, values url.Values) (accountTokens, error) {
	var t accountTokens
	values.Set("client_id", a.clientID)
	values.Set("client_secret", a.clientSecret)
	req, err := http.NewRequestWithContext(ctx, "POST", a.authBase+"/accounts/oauth/token", strings.NewReader(values.Encode()))
	if err != nil {
		return t, i18n.E("web.something_wrong")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return t, i18n.E("web.mp_auth_unreachable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return t, i18n.E("web.mp_auth_rejected")
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&t) != nil || t.Access == "" || t.Refresh == "" || t.Expires < 1 || t.Expires > 604800 || !strings.EqualFold(t.Type, "bearer") {
		return t, i18n.E("web.mp_auth_unexpected")
	}
	return t, nil
}
func (a *accountOAuth) identity(ctx context.Context, token string) (string, string, error) {
	endpoint := a.apiBase + "/v2/me"
	for step := 0; step < 2; step++ {
		req, _ := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json")
		resp, err := a.client.Do(req)
		if err != nil {
			return "", "", i18n.E("web.mp_identity_failed")
		}
		if resp.StatusCode == 302 && step == 0 {
			location, err := resp.Location()
			resp.Body.Close()
			base, _ := url.Parse(a.apiBase)
			if err != nil || location.Scheme != base.Scheme || location.Host != base.Host || location.User != nil || location.RawQuery != "" || location.Fragment != "" || !regexp.MustCompile(`^/v2/users/[0-9]+$`).MatchString(location.Path) {
				return "", "", i18n.E("web.mp_identity_redirect")
			}
			endpoint = location.String()
			continue
		}
		var user struct {
			ID   json.Number `json:"userId"`
			Name string      `json:"name"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&user)
		resp.Body.Close()
		if resp.StatusCode != 200 || err != nil || !regexp.MustCompile(`^[0-9]+$`).MatchString(string(user.ID)) {
			return "", "", i18n.E("web.mp_identity_failed")
		}
		if user.Name == "" {
			user.Name = "Marktplaats account " + string(user.ID)
		}
		return string(user.ID), user.Name, nil
	}
	return "", "", i18n.E("web.mp_identity_failed")
}
func (a *accountOAuth) status(lang i18n.Lang) (map[string]any, error) {
	result := map[string]any{"configured": a.configured(), "connected": false, "name": "", "status": "not_connected", "automatic_available": false, "reason": config.ErrMessagingUnavailable.Text(lang)}
	account, err := a.store.Queries.MarktplaatsAccount(context.Background())
	if errors.Is(err, pgx.ErrNoRows) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	name, secret, expiry := account.Name, account.Secret, account.ExpiresAt.UnixMilli()
	result["name"] = name
	result["expires_ms"] = expiry
	if _, err = a.unseal(secret); err != nil || !a.configured() {
		result["status"] = "reconnect_required"
		return result, nil
	}
	result["connected"] = true
	result["status"] = "connected"
	if expiry <= time.Now().UnixMilli() {
		result["status"] = "refresh_required"
	}
	return result, nil
}
func registerAccountRoutes(rt *routes, s *store.Store) {
	a := newAccountOAuth(s)
	registerOAuthRoutes(rt, a)
}
func registerOAuthRoutes(rt *routes, a *accountOAuth) {
	s := a.store
	rt.admin("GET /api/marktplaats/account", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.status(i18n.FromRequest(r))
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		writeJSON(w, v)
	})
	rt.admin("POST /api/marktplaats/connect", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		if !a.configured() {
			apiError(w, r, 409, i18n.E("web.mp_not_configured"))
			return
		}
		redirect, _ := url.Parse(a.redirect)
		if redirect.Host != r.Host {
			apiError(w, r, 409, i18n.E("web.mp_wrong_host"))
			return
		}
		random := make([]byte, 32)
		if _, err := rand.Read(random); err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		state := hex.EncodeToString(random)
		hash := sha256.Sum256([]byte(state))
		// One connection at a time: a new one makes the earlier link invalid.
		err := s.InTx(r.Context(), func(q *db.Queries) error {
			if err := q.DeleteOAuthStates(r.Context()); err != nil {
				return err
			}
			return q.InsertOAuthState(r.Context(), db.InsertOAuthStateParams{StateHash: hash[:], ExpiresAt: time.Now().Add(10 * time.Minute)})
		})
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "mp_oauth_state", Value: state, Path: "/api/marktplaats/callback", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 600})
		q := url.Values{"response_type": {"code"}, "client_id": {a.clientID}, "redirect_uri": {a.redirect}, "state": {state}}
		if a.scope != "" {
			q.Set("scope", a.scope)
		}
		writeJSON(w, map[string]string{"url": a.authBase + "/accounts/oauth/authorize?" + q.Encode()})
	})
	rt.admin("GET /api/marktplaats/callback", func(w http.ResponseWriter, r *http.Request) {
		state := r.URL.Query().Get("state")
		cookie, err := r.Cookie("mp_oauth_state")
		hash := sha256.Sum256([]byte(state))
		redirect, _ := url.Parse(a.redirect)
		valid := a.configured() && redirect.Host == r.Host && err == nil && state != "" && subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(state)) == 1
		if valid {
			// Each state works once, on whichever web copy the callback reaches.
			n, err := s.Queries.TakeOAuthState(r.Context(), db.TakeOAuthStateParams{StateHash: hash[:], Now: time.Now()})
			if err != nil {
				apiError(w, r, 500, i18n.E("web.mp_check_failed"))
				return
			}
			valid = n == 1
		}
		if !valid {
			apiError(w, r, 400, i18n.E("web.mp_state_invalid"))
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "mp_oauth_state", Value: "", Path: "/api/marktplaats/callback", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1})
		if r.URL.Query().Get("error") != "" || r.URL.Query().Get("code") == "" {
			http.Redirect(w, r, "/?account=cancelled", http.StatusSeeOther)
			return
		}
		t, err := a.exchange(r.Context(), url.Values{"grant_type": {"authorization_code"}, "code": {r.URL.Query().Get("code")}, "redirect_uri": {a.redirect}})
		if err != nil {
			apiError(w, r, 502, err)
			return
		}
		id, name, err := a.identity(r.Context(), t.Access)
		if err != nil {
			apiError(w, r, 502, err)
			return
		}
		secret, err := a.seal(t)
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		err = s.Queries.SaveMarktplaatsAccount(r.Context(), db.SaveMarktplaatsAccountParams{AccountID: id, Name: name, Secret: secret, ExpiresAt: time.Now().Add(time.Duration(t.Expires) * time.Second)})
		if err != nil {
			apiError(w, r, 500, i18n.E("web.mp_save_failed"))
			return
		}
		http.Redirect(w, r, "/?account=connected", http.StatusSeeOther)
	})
	rt.admin("POST /api/marktplaats/refresh", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		if !a.configured() {
			apiError(w, r, 409, i18n.E("web.mp_integration_off"))
			return
		}
		// The refresh token works once, so the account stays locked while it
		// is used: a second refresh, on any web copy, waits and then finds
		// fresh tokens.
		var failure error
		err := s.InTx(r.Context(), func(q *db.Queries) error {
			account, err := q.MarktplaatsAccountForUpdate(r.Context())
			if errors.Is(err, pgx.ErrNoRows) {
				failure = apiFailure{409, i18n.E("web.mp_connect_first")}
				return nil
			}
			if err != nil {
				return err
			}
			if account.ExpiresAt.After(time.Now().Add(time.Minute)) {
				return nil
			}
			t, err := a.unseal(account.Secret)
			if err == nil {
				t, err = a.exchange(r.Context(), url.Values{"grant_type": {"refresh_token"}, "refresh_token": {t.Refresh}})
			}
			if err != nil {
				failure = apiFailure{502, i18n.E("web.mp_refresh_failed")}
				return nil
			}
			secret, err := a.seal(t)
			if err == nil {
				err = q.RefreshMarktplaatsAccount(r.Context(), db.RefreshMarktplaatsAccountParams{Secret: secret, ExpiresAt: time.Now().Add(time.Duration(t.Expires) * time.Second)})
			}
			if err != nil {
				failure = apiFailure{500, i18n.E("web.mp_refresh_save")}
				return err
			}
			return nil
		})
		var f apiFailure
		if errors.As(failure, &f) {
			apiError(w, r, f.status, f.err)
			return
		}
		if err != nil {
			apiError(w, r, 500, i18n.E("web.mp_refresh_save"))
			return
		}
		v, err := a.status(i18n.FromRequest(r))
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		writeJSON(w, v)
	})
	rt.admin("POST /api/marktplaats/disconnect", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		err := s.InTx(r.Context(), func(q *db.Queries) error {
			if err := q.DeleteOAuthStates(r.Context()); err != nil {
				return err
			}
			if err := q.DeleteMarktplaatsAccount(r.Context()); err != nil {
				return err
			}
			if err := q.CancelAllDrafts(r.Context(), "Account disconnected"); err != nil {
				return err
			}
			return q.SetMessagingPaused(r.Context(), true)
		})
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		writeJSON(w, map[string]string{"status": "disconnected"})
	})
}

// apiFailure is an error answer decided inside a transaction.
type apiFailure struct {
	status int
	err    *i18n.Error
}

func (f apiFailure) Error() string { return f.err.Error() }
