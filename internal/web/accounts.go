package web

import (
	"context"
	"net/http"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

type accountKey struct{}

// accountFrom returns the signed-in account of a request. A request without one
// runs as nobody: there is no account to fall back to.
func accountFrom(r *http.Request) (store.Account, bool) {
	account, ok := r.Context().Value(accountKey{}).(store.Account)
	return account, ok
}

// withAccount makes account the request's account. Its language answers a
// request that doesn't say which one it wants (i18n.FromRequest).
func withAccount(r *http.Request, account store.Account) *http.Request {
	r = i18n.WithAccountLanguage(r, account.Language)
	return r.WithContext(context.WithValue(r.Context(), accountKey{}, account))
}

// agentKey marks a request an AI agent made with a key or an OAuth token
// (mcp_tools.go), not a browser session. Its value is the key or app it came
// with (agentCredKey), empty when unknown.
type agentKey struct{}

// agentCredKey carries the key or app of a tool call, from addTool to call.
type agentCredKey struct{}

func withAgentCred(ctx context.Context, cred store.AgentCred) context.Context {
	return context.WithValue(ctx, agentCredKey{}, cred)
}

// withAgent marks r as an agent's, with the key or app its context carries.
func withAgent(r *http.Request) *http.Request {
	cred, _ := r.Context().Value(agentCredKey{}).(store.AgentCred)
	return r.WithContext(context.WithValue(r.Context(), agentKey{}, cred))
}

// byAgent reports whether r came through an AI agent's key.
func byAgent(r *http.Request) bool {
	_, by := r.Context().Value(agentKey{}).(store.AgentCred)
	return by
}

// agentCred is the key or app an agent's request came with; the store
// refuses an empty one (store.ErrAgentAccessEnded).
func agentCred(r *http.Request) store.AgentCred {
	cred, _ := r.Context().Value(agentKey{}).(store.AgentCred)
	return cred
}

var (
	errSignIn    = i18n.E("web.signin_required")
	errAdminOnly = i18n.E("web.admin_only")
)

// access says who may use a route. The zero value refuses everyone.
type access int

const (
	accessNone  access = iota
	accessOpen         // anyone, signed in or not
	accessUser         // any signed-in account
	accessAdmin        // what all accounts share
)

// routes is the app's routes. Nothing is added to the mux except through open,
// user and admin, so every route says who may use it, and check refuses a
// request for a route that did not.
type routes struct {
	mux    *http.ServeMux
	levels map[string]access
	// assesses counts the deal lists each account assessed (#111), for the
	// deals route and get_updates together.
	assesses *window
}

func newRoutes() *routes {
	return &routes{mux: http.NewServeMux(), levels: map[string]access{}, assesses: newWindow()}
}

// assessGate returns ctx with the account's limit on assessed deal lists.
func (t *routes) assessGate(ctx context.Context, account string) context.Context {
	return store.WithAssessGate(ctx, func() bool {
		_, ok := t.assesses.allow(account, assessesPerMinute)
		return ok
	})
}

func (t *routes) add(level access, pattern string, handler http.HandlerFunc) {
	t.levels[pattern] = level
	t.mux.HandleFunc(pattern, handler)
}

func (t *routes) open(pattern string, handler http.HandlerFunc) {
	t.add(accessOpen, pattern, handler)
}

func (t *routes) admin(pattern string, handler http.HandlerFunc) {
	t.add(accessAdmin, pattern, handler)
}

// user adds a route for any signed-in account, which its handler is given.
func (t *routes) user(pattern string, handler func(http.ResponseWriter, *http.Request, store.Account)) {
	t.add(accessUser, pattern, func(w http.ResponseWriter, r *http.Request) {
		account, ok := accountFrom(r)
		if !ok {
			apiError(w, r, http.StatusUnauthorized, errSignIn)
			return
		}
		handler(w, r, account)
	})
}

// check returns the status and error that refuse a request for its route, or nil.
// A request that matches no route is not refused here: the mux answers it with
// a 404 or 405.
func (t *routes) check(r *http.Request) (int, error) {
	_, pattern := t.mux.Handler(r)
	if pattern == "" {
		return 0, nil
	}
	account, signedIn := accountFrom(r)
	switch t.levels[pattern] {
	case accessOpen:
		return 0, nil
	case accessUser:
		if !signedIn {
			return http.StatusUnauthorized, errSignIn
		}
		return 0, nil
	case accessAdmin:
		if !signedIn {
			return http.StatusUnauthorized, errSignIn
		}
		if !account.Admin() {
			return http.StatusForbidden, errAdminOnly
		}
		return 0, nil
	}
	return http.StatusForbidden, errAdminOnly
}
