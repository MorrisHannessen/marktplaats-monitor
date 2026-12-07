package web

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// AI agents (#33). An account makes a key on Profiel or /koppelen, and an
// agent such as Claude Code, Codex or Cursor sends it with every call to /mcp
// as "Authorization: Bearer mm_…". The tools there do what the account can do
// on its dashboard, through the dashboard's own routes (mcp_tools.go), so the
// limits are the same. Every key acts as a normal account, an admin's too:
// admin routes are never reached and the normal limits apply, so a leaked key
// can do no more than one normal account.
//
// Claude on claude.ai and ChatGPT sign in with OAuth instead (oauth.go), and
// their access tokens work the same way.
const (
	mcpPath      = "/mcp"
	mcpKeyPrefix = "mm_"
	// mcpKeysMax is how many keys an account may have at a time.
	mcpKeysMax = 5
	// mcpCallsPerMinute is how many tool calls an account may make a minute.
	mcpCallsPerMinute = 60
)

var (
	errMCPKeyLimit    = i18n.E("mcp.key_limit", mcpKeysMax)
	errMCPKeyNotFound = i18n.E("mcp.key_not_found")
)

// mcpKeyView is a key as Profiel lists it. The key itself is shown once, when
// it is made; after that only its last four characters are known.
type mcpKeyView struct {
	ID         string     `json:"id"`
	Hint       string     `json:"hint"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

// newMCPKey makes a key: mm_ and 32 random bytes. Only its SHA-256 is stored.
func newMCPKey() (string, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return mcpKeyPrefix + base64.RawURLEncoding.EncodeToString(random), nil
}

func registerMCPKeyRoutes(rt *routes, st *store.Store) {
	rt.user("GET /api/account/mcp-keys", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		rows, err := st.Queries.ListMCPKeys(r.Context(), account.ID)
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		keys := make([]mcpKeyView, len(rows))
		for i, row := range rows {
			keys[i] = mcpKeyView{row.ID, row.Hint, row.CreatedAt, row.LastUsedAt}
		}
		writeJSON(w, map[string]any{"keys": keys, "max": mcpKeysMax})
	})
	rt.user("POST /api/account/mcp-keys", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		if !emptyBody(w, r) {
			return
		}
		key, err := newMCPKey()
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		// A key is a way in that outlives the session, so the session must
		// have proved it's the owner (#107). Holding the account's row, a
		// clean-up that ends the keys can't miss this one, and two requests
		// can't both pass the count.
		now := time.Now()
		var row db.CreateMCPKeyRow
		err = st.WithReauth(r.Context(), account.ID, sessionHash(r), now, func(q *db.Queries, _ db.LockAccountRow) error {
			n, err := q.CountMCPKeys(r.Context(), account.ID)
			if err != nil {
				return err
			}
			if n >= mcpKeysMax {
				return errMCPKeyLimit
			}
			row, err = q.CreateMCPKey(r.Context(), db.CreateMCPKeyParams{UserID: account.ID, TokenHash: hashToken(key), Hint: key[len(key)-4:], CreatedAt: now})
			return err
		})
		if errors.Is(err, errMCPKeyLimit) {
			apiError(w, r, http.StatusConflict, errMCPKeyLimit)
			return
		}
		if err != nil {
			accountError(w, r, err)
			return
		}
		slog.Info("mcp key made", "user_id", account.ID, "key_id", row.ID)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, struct {
			mcpKeyView
			Key string `json:"key"`
		}{mcpKeyView{row.ID, row.Hint, row.CreatedAt, row.LastUsedAt}, key})
	})
	rt.user("POST /api/account/mcp-keys/{id}/revoke", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		if !emptyBody(w, r) {
			return
		}
		id := r.PathValue("id")
		if !UUIDPattern.MatchString(id) {
			apiError(w, r, http.StatusNotFound, errMCPKeyNotFound)
			return
		}
		// Under the watches lock, with the link codes it could have made (#158).
		found, err := st.RevokeMCPKey(r.Context(), account.ID, id, time.Now())
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		if !found {
			apiError(w, r, http.StatusNotFound, errMCPKeyNotFound)
			return
		}
		slog.Info("mcp key revoked", "user_id", account.ID, "key_id", id)
		writeJSON(w, map[string]string{"status": "revoked"})
	})
}

// mcpHandler serves /mcp: the MCP server, for a request with a working key.
// It has no sessions, and answers with plain JSON, so any web copy answers
// any request. It skips the session, CSRF and JSON checks of AppHandler: a
// key is no cookie, so a page on another site can't send one along.
func mcpHandler(st *store.Store, f front, o *oauthServer, server *mcp.Server) http.Handler {
	serve := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, MaxRequestBodyBytes: 1 << 20,
		// AppHandler checks the Host header against APP_HOSTS already; the
		// SDK's own check would refuse a proxy on the same machine.
		DisableLocalhostProtection: true,
	})
	// Limits (#111): keys of ours that don't exist, per address, since each
	// costs a lookup; and every request of an account. OAuth tokens aren't
	// counted: claude.ai and ChatGPT send their expired ones every hour, from
	// shared addresses, and a cleaned-up one looks like one that never was.
	badKeys, requests := newWindow(), newWindow()
	// Keys that worked in the last 10 minutes pass an address that is held:
	// someone behind the same address can't lock their owner out.
	goodKeys := newRecent(10 * time.Minute)
	unknown := func(r *http.Request) error {
		for _, c := range limitKeys(f.clientIP(r), badMCPKeysPerMinute) {
			badKeys.allow(c.key, c.max)
		}
		return auth.ErrInvalidToken
	}
	verify := func(ctx context.Context, token string, r *http.Request) (*auth.TokenInfo, error) {
		if len(token) > 128 {
			return nil, auth.ErrInvalidToken
		}
		now := time.Now()
		if strings.HasPrefix(token, oauthAccessPrefix) {
			account, grant, err := o.accessAccount(ctx, r, token)
			if err != nil {
				slog.Error("mcp oauth token", "error", err)
				return nil, errors.New("something went wrong")
			}
			if account == nil {
				return nil, auth.ErrInvalidToken
			}
			return &auth.TokenInfo{UserID: account.ID, Scopes: []string{oauthScope}, Expiration: now.Add(time.Hour),
				Extra: map[string]any{mcpAccountKey: *account, mcpCredKey: store.AgentCred{GrantID: grant}}}, nil
		}
		if !strings.HasPrefix(token, mcpKeyPrefix) {
			return nil, auth.ErrInvalidToken
		}
		row, err := st.Queries.MCPKeyAccount(ctx, hashToken(token))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, unknown(r)
		}
		if err == nil {
			goodKeys.add(string(hashToken(token)))
		}
		if err == nil && (row.LastUsedAt == nil || row.LastUsedAt.Before(now.Add(-time.Minute))) {
			// Marked at most once a minute, so a busy agent doesn't write on every request.
			err = st.Queries.TouchMCPKey(ctx, db.TouchMCPKeyParams{ID: row.KeyID, Now: &now})
		}
		if err != nil {
			slog.Error("mcp key", "error", err)
			// The middleware writes the error's text: not the database's.
			return nil, errors.New("something went wrong")
		}
		// A normal account, whatever its role: see the top of this file.
		account := store.Account{ID: row.ID, Email: row.Email, Role: store.RoleUser, Language: i18n.Lang(row.Language)}
		// The key works until it is revoked; the expiry is only for this request.
		return &auth.TokenInfo{UserID: row.ID, Expiration: now.Add(time.Hour), Extra: map[string]any{mcpAccountKey: account, mcpCredKey: store.AgentCred{KeyID: row.KeyID}}}, nil
	}
	perAccount := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if info := auth.TokenInfoFromContext(r.Context()); info != nil {
			if wait, ok := requests.allow(info.UserID, mcpRequestsPerMinute); !ok {
				tooMany(w, r, wait)
				return
			}
		}
		serve.ServeHTTP(w, r)
	})
	protected := auth.RequireBearerToken(verify, nil)(perAccount)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// An address that sent too many keys that don't exist waits with its
		// keys, before any lookup. Requests without a key, or with an OAuth
		// token, go on: claude.ai and ChatGPT send those from shared addresses.
		// The token as the SDK reads it (auth.RequireBearerToken).
		if fields := strings.Fields(r.Header.Get("Authorization")); len(fields) == 2 && strings.EqualFold(fields[0], "bearer") &&
			strings.HasPrefix(fields[1], mcpKeyPrefix) && !goodKeys.has(string(hashToken(fields[1]))) {
			for _, c := range limitKeys(f.clientIP(r), badMCPKeysPerMinute) {
				if wait, over := badKeys.over(c.key, c.max); over {
					tooMany(w, r, wait)
					return
				}
			}
		}
		// Against DNS rebinding and other sites' pages: a browser's request
		// must come from our own origin (fromAgentOrUs). Agents send neither
		// Origin nor Sec-Fetch-Site.
		if !f.fromAgentOrUs(r) {
			apiError(w, r, http.StatusForbidden, i18n.E("web.cross_origin"))
			return
		}
		protected.ServeHTTP(bearerChallenge{w, o.resourceMetadataURL(r)}, r)
	})
}

// mcpAccountKey is where a key's account travels in auth.TokenInfo.Extra.
const mcpAccountKey = "account"

// mcpCredKey is where the key or app (store.AgentCred) travels next to it.
const mcpCredKey = "cred"

// mcpAccount is the account of the key a tool call came with.
func mcpAccount(req *mcp.CallToolRequest) (store.Account, bool) {
	if req == nil || req.Extra == nil || req.Extra.TokenInfo == nil {
		return store.Account{}, false
	}
	account, ok := req.Extra.TokenInfo.Extra[mcpAccountKey].(store.Account)
	return account, ok
}

// bearerChallenge adds the WWW-Authenticate header a 401 must carry
// (RFC 6750), with where the OAuth metadata is (RFC 9728): Claude and ChatGPT
// find the sign-in through it.
type bearerChallenge struct {
	http.ResponseWriter
	metadata string
}

func (c bearerChallenge) WriteHeader(code int) {
	if code == http.StatusUnauthorized {
		c.Header().Set("WWW-Authenticate", `Bearer realm="marktplaats-monitor", resource_metadata="`+c.metadata+`", scope="`+oauthScope+`"`)
	}
	c.ResponseWriter.WriteHeader(code)
}

func (c bearerChallenge) Unwrap() http.ResponseWriter { return c.ResponseWriter }

func (c bearerChallenge) Flush() {
	if f, ok := c.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
