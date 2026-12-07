package web

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"marktplaats-monitor/internal/clientfetch"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// OAuth for MCP (#33). Claude on claude.ai and ChatGPT only connect to /mcp
// with OAuth, so the app is its own authorization server: the user signs in
// with the account they have, and Toestaan on /oauth/authorize lets the app
// in. The tokens then work like an mm_ key (mcp.go): a normal account, whatever
// its role.
//
//   - /.well-known/oauth-protected-resource[/mcp]: where /mcp's tokens come from (RFC 9728)
//   - /.well-known/oauth-authorization-server: the endpoints below (RFC 8414)
//   - /oauth/authorize: the consent page, an app page; /api/oauth/authorize behind it
//   - /oauth/token: codes and refresh tokens; /oauth/register (RFC 7591); /oauth/revoke (RFC 7009)
//
// A client is registered, or its client_id is an https URL with its metadata
// document (Client ID Metadata Documents), which Claude uses. PKCE S256 is
// required. Tokens and codes are stored as their SHA-256 only.
const (
	oauthScope          = "account"
	oauthCodeLifetime   = time.Minute
	oauthAccessLifetime = time.Hour
	// A refresh token works until it has gone unused this long.
	oauthRefreshIdle = 30 * 24 * time.Hour
	// Per IPv4 address or IPv6 /48. ChatGPT registers a client for every user who adds the app,
	// all from OpenAI's addresses, so this is a guard against floods only.
	oauthRegistrationsPerHour = 100
	// At most this many registered clients nobody used yet, from the last
	// day, from all addresses together (#110). The outbox loop deletes them
	// after a day (store.OAuthClientIdle).
	oauthUnusedClients = 1000
	// A registered client's redirect URI, at most (#110).
	oauthRedirectURIMax = 512
	oauthAccessPrefix   = "mma_"
	oauthRefreshPrefix  = "mmr_"
	oauthClientPrefix   = "mmc_"
	oauthSecretPrefix   = "mms_"
	// A metadata document: its size, how long its fetch may take, and how
	// long it is used before it is read again.
	clientDocMax     = 5 << 10
	clientDocTimeout = 3 * time.Second
	clientDocTTL     = 24 * time.Hour
	// A refresh token used again within this long after its first use is a
	// client that retried a lost answer, or refreshed twice at once: it gets
	// a fresh pair, and the refresh token of its first use stops working (#108).
	oauthReuseGrace = time.Minute
)

// errUsedTwice: a code used at the same moment by another request.
var errUsedTwice = errors.New("code used twice")

// errTooManyRegistrations: the address registered oauthRegistrationsPerHour
// clients in the last hour.
var errTooManyRegistrations = errors.New("too many registrations")

// errRegistrationsFull: oauthUnusedClients are waiting for their first use.
var errRegistrationsFull = errors.New("too many unused clients")

// errGrantGone: the grant ended while its token was being used.
var errGrantGone = errors.New("grant gone")

// errTokenReused: a refresh token that was used, or retired, before the grace
// minute; its grant ends.
type errTokenReused struct{ reason string }

func (e errTokenReused) Error() string { return e.reason }

// reuseReason tells the log why a grant ended: a refresh token used twice
// (someone may have copied it), or one retired by a newer refresh of the same
// grant (two copies of a client, or a thief, refreshed at once).
func reuseReason(usedAt time.Time) string {
	if usedAt.Unix() == 0 {
		return "retired refresh token used"
	}
	return "refresh token used twice"
}

var (
	errOAuthClient   = i18n.E("oauth.client_unknown")
	errOAuthBusy     = i18n.E("oauth.client_busy")
	errOAuthRedirect = i18n.E("oauth.redirect_unknown")
	errOAuthGrant    = i18n.E("oauth.grant_not_found")
)

// The endpoints a client calls without a session. AppHandler sends them here
// before its session, CSRF and JSON checks: they use PKCE, a client secret or
// a token instead, and no cookie.
var oauthPaths = map[string]bool{
	"/.well-known/oauth-protected-resource":     true,
	"/.well-known/oauth-protected-resource/mcp": true,
	"/.well-known/oauth-authorization-server":   true,
	"/oauth/token":    true,
	"/oauth/register": true,
	"/oauth/revoke":   true,
}

type oauthServer struct {
	st *store.Store
	f  front
	// http fetches metadata documents; tests replace it.
	http *http.Client
	// fetches limits those fetches (#104).
	fetches *clientFetches
	// anyPort lets tests fetch from a test server's port; otherwise only 443.
	anyPort bool
}

func newOAuthServer(st *store.Store, f front) *oauthServer {
	return &oauthServer{st: st, f: f, http: publicHTTPClient(), fetches: newClientFetches()}
}

// The site's address, which is the issuer, and /mcp's, which is the resource.
func (o *oauthServer) issuer(r *http.Request) string   { return o.f.origin(r) }
func (o *oauthServer) resource(r *http.Request) string { return o.f.origin(r) + mcpPath }
func (o *oauthServer) resourceMetadataURL(r *http.Request) string {
	return o.f.origin(r) + "/.well-known/oauth-protected-resource" + mcpPath
}

// ServeHTTP serves the paths in oauthPaths. Anyone may call them from a
// browser too: they hold no cookie, so allowing every origin gives nothing away.
func (o *oauthServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, MCP-Protocol-Version")
		w.Header().Set("Access-Control-Max-Age", "86400")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	switch r.URL.Path {
	case "/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, map[string]any{
			"resource":                 o.resource(r),
			"authorization_servers":    []string{o.issuer(r)},
			"scopes_supported":         []string{oauthScope},
			"bearer_methods_supported": []string{"header"},
			"resource_name":            "Marktplaats Monitor",
			"resource_documentation":   o.f.origin(r) + "/llms.txt",
		})
	case "/.well-known/oauth-authorization-server":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		site := o.issuer(r)
		writeJSON(w, map[string]any{
			"issuer":                                         site,
			"authorization_endpoint":                         site + "/oauth/authorize",
			"token_endpoint":                                 site + "/oauth/token",
			"registration_endpoint":                          site + "/oauth/register",
			"revocation_endpoint":                            site + "/oauth/revoke",
			"scopes_supported":                               []string{oauthScope},
			"response_types_supported":                       []string{"code"},
			"response_modes_supported":                       []string{"query"},
			"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
			"code_challenge_methods_supported":               []string{"S256"},
			"token_endpoint_auth_methods_supported":          []string{"none", "client_secret_post", "client_secret_basic"},
			"revocation_endpoint_auth_methods_supported":     []string{"none", "client_secret_post", "client_secret_basic"},
			"client_id_metadata_document_supported":          true,
			"authorization_response_iss_parameter_supported": true,
			"service_documentation":                          site + "/llms.txt",
		})
	case "/oauth/register":
		o.register(w, r)
	case "/oauth/token":
		o.token(w, r)
	case "/oauth/revoke":
		o.revoke(w, r)
	default:
		http.NotFound(w, r)
	}
}

// oauthError writes an OAuth error answer (RFC 6749 5.2).
func oauthError(w http.ResponseWriter, status int, code, description string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(status)
	body := map[string]string{"error": code}
	if description != "" {
		body["error_description"] = description
	}
	_ = json.NewEncoder(w).Encode(body)
}

func randomToken(prefix string) (string, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(random), nil
}

/* ---------- Clients ---------- */

// oauthClient is a client as the endpoints need it.
type oauthClient struct {
	ID           string
	Name         string
	RedirectURIs []string
	SecretHash   []byte
}

// AppSchemes is the apps' own redirect schemes that are allowed besides one
// with a dot in it (reverse DNS, RFC 8252 7.1, such as com.example.app). Every
// other scheme is refused: one the system or a browser handles would start a
// program, or open a web site, from our own page (#112). To allow a new app,
// add its scheme here (docs/MCP.md).
var AppSchemes = map[string]bool{
	"cursor": true, "vscode": true, "vscode-insiders": true, "windsurf": true, "claude": true,
}

// redirectURIAllowed reports whether a client may send users back to raw:
// https, a loopback address over http (Claude Code and other apps on the
// user's computer listen there, RFC 8252 7.3), or an app's own scheme: one
// with a dot, or one in AppSchemes. Never one a browser would run or show
// itself.
func redirectURIAllowed(raw string) bool {
	if len(raw) > 2000 || !ascii(raw) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" || u.User != nil || u.Opaque != "" {
		return false
	}
	switch scheme := strings.ToLower(u.Scheme); scheme {
	case "https":
		return u.Host != ""
	case "http":
		host := u.Hostname()
		return host == "localhost" || host == "127.0.0.1" || host == "::1"
	default:
		if !AppSchemes[scheme] && !strings.Contains(scheme, ".") {
			return false
		}
		// A reverse-DNS name that hands the address to a browser would send
		// the code to any web site, behind a name the consent page can't show.
		if strings.Contains(scheme, "http") || strings.Contains(scheme, "browser") || strings.Contains(scheme, "chrome") {
			return false
		}
		return u.Host != "" || u.Path != ""
	}
}

// ascii reports whether s is plain ASCII. A redirect URI must be: the consent
// page shows its host, and clаude.ai with a Cyrillic а would look like
// claude.ai. An international domain still works in its xn-- form.
func ascii(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// redirectHost is what the consent page shows of a redirect URI: the host it
// sends the user back to, or an app's scheme. Anyone can register a client
// called "Claude", but not one that returns to claude.ai.
func redirectHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if u.Scheme == "http" || u.Scheme == "https" {
		return u.Hostname()
	}
	return u.Scheme + "://" + u.Host
}

// redirectURIMatches compares a redirect URI with a registered one exactly,
// except that a loopback address may use any port (RFC 8252 7.3).
func redirectURIMatches(registered, given string) bool {
	if registered == given {
		return true
	}
	r, err1 := url.Parse(registered)
	g, err2 := url.Parse(given)
	if err1 != nil || err2 != nil || r.Scheme != "http" || g.Scheme != "http" {
		return false
	}
	host := r.Hostname()
	if host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return false
	}
	return g.Hostname() == host && r.Path == g.Path && r.RawQuery == g.RawQuery
}

func (o *oauthServer) register(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		oauthError(w, http.StatusMethodNotAllowed, "invalid_request", "use POST")
		return
	}
	if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media != "application/json" {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "send the client metadata as JSON")
		return
	}
	var in struct {
		RedirectURIs            []string `json:"redirect_uris"`
		ClientName              string   `json:"client_name"`
		TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
		GrantTypes              []string `json:"grant_types"`
		ResponseTypes           []string `json:"response_types"`
		Scope                   string   `json:"scope"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "the body is not valid JSON")
		return
	}
	if len(in.RedirectURIs) == 0 || len(in.RedirectURIs) > 10 {
		oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "give one to ten redirect_uris")
		return
	}
	for _, uri := range in.RedirectURIs {
		if len(uri) > oauthRedirectURIMax {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "a redirect URI may be at most 512 characters")
			return
		}
		if !redirectURIAllowed(uri) {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "a redirect URI must be https, a loopback address, or an app's own scheme")
			return
		}
	}
	method := cmp.Or(in.TokenEndpointAuthMethod, "none")
	if method != "none" && method != "client_secret_post" && method != "client_secret_basic" {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "token_endpoint_auth_method must be none, client_secret_post or client_secret_basic")
		return
	}
	grants := in.GrantTypes
	if len(grants) == 0 {
		grants = []string{"authorization_code"}
	}
	for _, grant := range grants {
		if grant != "authorization_code" && grant != "refresh_token" {
			oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "grant_types may only hold authorization_code and refresh_token")
			return
		}
	}
	responses := in.ResponseTypes
	if len(responses) == 0 {
		responses = []string{"code"}
	}
	if len(responses) != 1 || responses[0] != "code" {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "response_types must be code")
		return
	}
	name := clientName(in.ClientName, redirectHost(in.RedirectURIs[0]))

	now := time.Now()
	// Per IPv4 address or IPv6 /48: a /48 is 65,536 /64s, which one free
	// tunnel can rotate through (#110).
	ip := wideKey(o.f.clientIP(r))
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	clientID := oauthClientPrefix + base64.RawURLEncoding.EncodeToString(random)
	var secret string
	var secretHash []byte
	if method != "none" {
		var err error
		if secret, err = randomToken(oauthSecretPrefix); err != nil {
			oauthError(w, http.StatusInternalServerError, "server_error", "")
			return
		}
		secretHash = hashToken(secret)
	}
	// Counted and stored under locks, so a burst at the same moment can't
	// pass the limits (#110): the address's first, so one address over its
	// limit only waits for itself, then the one for the total.
	err := pgx.BeginFunc(r.Context(), o.st.DB, func(tx pgx.Tx) error {
		q := o.st.Queries.WithTx(tx)
		// A burst doesn't hold the pool's connections for long.
		if _, err := tx.Exec(r.Context(), "SET LOCAL lock_timeout = '3s'"); err != nil {
			return err
		}
		if err := q.LockOAuthRegistrations(r.Context(), ip); err != nil {
			return err
		}
		n, err := q.CountOAuthRegistrations(r.Context(), db.CountOAuthRegistrationsParams{RegisteredBy: &ip, WindowStart: now.Add(-time.Hour)})
		if err != nil {
			return err
		}
		if n >= oauthRegistrationsPerHour {
			return errTooManyRegistrations
		}
		if err := q.LockAllOAuthRegistrations(r.Context()); err != nil {
			return err
		}
		unused, err := q.CountUnusedOAuthClients(r.Context(), now.Add(-store.OAuthClientIdle))
		if err != nil {
			return err
		}
		if unused >= oauthUnusedClients {
			return errRegistrationsFull
		}
		return q.CreateRegisteredClient(r.Context(), db.CreateRegisteredClientParams{
			ClientID: clientID, Name: name, RedirectUris: in.RedirectURIs, SecretHash: secretHash, RegisteredBy: &ip, Now: now,
		})
	})
	if errors.Is(err, errRegistrationsFull) {
		slog.Warn("oauth register refused: too many unused clients", "cap", oauthUnusedClients)
		w.Header().Set("Retry-After", "600")
		oauthError(w, http.StatusTooManyRequests, "invalid_request", "too many registrations right now; try again later")
		return
	}
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "55P03" {
		w.Header().Set("Retry-After", "10")
		oauthError(w, http.StatusTooManyRequests, "invalid_request", "too many registrations right now; try again later")
		return
	}
	if errors.Is(err, errTooManyRegistrations) {
		w.Header().Set("Retry-After", "3600")
		oauthError(w, http.StatusTooManyRequests, "invalid_request", "too many registrations from this address; try again in an hour")
		return
	}
	if err != nil {
		slog.Error("oauth register", "error", err)
		oauthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	slog.Info("oauth client registered", "client_id", clientID, "auth", method)
	out := map[string]any{
		"client_id": clientID, "client_id_issued_at": now.Unix(), "client_name": name,
		"redirect_uris": in.RedirectURIs, "grant_types": grants, "response_types": responses,
		"token_endpoint_auth_method": method, "scope": oauthScope,
	}
	if secret != "" {
		out["client_secret"] = secret
		out["client_secret_expires_at"] = 0
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(out)
}

// clientName is the name an app gives itself, as the consent page shows it:
// without control and format characters, which could turn the text around
// the host (a right-to-left override), without brackets, separators and
// address characters, and at most 60
// characters (#112). An empty name is fallback.
func clientName(name, fallback string) string {
	name = cleanName(name, "()[]{}<>·•|/:@")
	if name == "" {
		// The fallback is the client_id, an address: cleaned the same way,
		// except for the characters an address has.
		name = cleanName(fallback, "()[]{}<>")
	}
	return truncateRunes(name, 60)
}

// cleanName is name on one line without control and format characters, nor
// any of drop. Brackets, separators and address characters: a name such as
// "Claude (claude.ai)" or "Claude · https://claude.ai" would look like it
// names a host, next to the real one the pages show apart.
func cleanName(name, drop string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune(drop, r) {
			return -1
		}
		return r
	}, name)
	return strings.Join(strings.Fields(name), " ")
}

func truncateRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) > n {
		return string(runes[:n])
	}
	return s
}

// client finds a client for /oauth/authorize, which account opened: a
// registered one, or one whose client_id is the URL of its metadata document,
// read again after a day. When reading it again fails, the copy from before
// still works. Fetches are limited (clientFetches): past the limit, a client
// that isn't stored is a busyError, which is errOAuthBusy.
func (o *oauthServer) client(ctx context.Context, id, account string) (oauthClient, error) {
	if !strings.HasPrefix(id, "https://") || len(id) > 512 {
		return o.storedClient(ctx, id)
	}
	row, err := o.st.Queries.GetOAuthClient(ctx, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return oauthClient{}, err
	}
	stored := err == nil && row.Kind == "metadata"
	now := time.Now()
	if stored && row.FetchedAt != nil && row.FetchedAt.After(now.Add(-clientDocTTL)) {
		return oauthClient{ID: row.ClientID, Name: clientName(row.Name, row.ClientID), RedirectURIs: row.RedirectUris}, nil
	}
	// Only a URL that could be fetched counts toward the limits: https, a
	// path, and port 443.
	if !clientDocumentURL(id) || !o.documentPort(id) {
		return oauthClient{}, errOAuthClient
	}
	if wait, reasons, ok := o.fetches.allow(account, id); !ok {
		if stored {
			return oauthClient{ID: row.ClientID, Name: clientName(row.Name, row.ClientID), RedirectURIs: row.RedirectUris}, nil
		}
		// Counted only when an app waits, not when its stored copy served.
		for _, r := range reasons {
			clientfetch.Refused(r)
		}
		return oauthClient{}, busyError{wait}
	}
	doc, err := o.fetchClientDocument(ctx, id)
	if err != nil {
		// A request that went away says nothing about the document; only a
		// failure of the fetch itself keeps the URL from being fetched again.
		if ctx.Err() == nil {
			o.fetches.fail(id)
		}
		slog.Warn("oauth client document", "user_id", account, "client_id", truncateRunes(id, 100), "error", err)
		if stored {
			return oauthClient{ID: row.ClientID, Name: clientName(row.Name, row.ClientID), RedirectURIs: row.RedirectUris}, nil
		}
		return oauthClient{}, errOAuthClient
	}
	if err := o.st.Queries.SaveMetadataClient(ctx, db.SaveMetadataClientParams{ClientID: id, Name: doc.Name, RedirectUris: doc.RedirectURIs, Now: now}); err != nil {
		return oauthClient{}, err
	}
	return doc, nil
}

// storedClient finds a client in the database only, for /oauth/token and
// /oauth/revoke: anyone may call those, so they never fetch a URL. A client
// that has a code or a token is stored anyway.
func (o *oauthServer) storedClient(ctx context.Context, id string) (oauthClient, error) {
	if id == "" || len(id) > 512 {
		return oauthClient{}, errOAuthClient
	}
	row, err := o.st.Queries.GetOAuthClient(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return oauthClient{}, errOAuthClient
	}
	if err != nil {
		return oauthClient{}, err
	}
	return oauthClient{ID: row.ClientID, Name: clientName(row.Name, row.ClientID), RedirectURIs: row.RedirectUris, SecretHash: row.SecretHash}, nil
}

// clientDocumentURL reports whether raw may be a client_id that is a
// metadata document's URL: https, with a path, nothing that a server could
// read in two ways.
func clientDocumentURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && u.Fragment == "" &&
		u.Path != "" && u.Path != "/" && !strings.Contains(u.Path, "/./") && !strings.Contains(u.Path, "/../") &&
		!strings.HasSuffix(u.Path, "/.") && !strings.HasSuffix(u.Path, "/..")
}

// documentPort reports whether raw names port 443, or none.
func (o *oauthServer) documentPort(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Port() == "" || u.Port() == "443" || o.anyPort)
}

// fetchClientDocument reads a client's metadata document. The URL is one
// someone else chose, so the fetch never reaches anything inside our network:
// https only, public addresses only, no redirects, at most 5 KB, 3 seconds.
func (o *oauthServer) fetchClientDocument(ctx context.Context, id string) (oauthClient, error) {
	if !clientDocumentURL(id) {
		return oauthClient{}, errors.New("not an https URL with a path")
	}
	ctx, cancel := context.WithTimeout(ctx, clientDocTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, id, nil)
	if err != nil {
		return oauthClient{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := o.http.Do(req)
	if err != nil {
		return oauthClient{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return oauthClient{}, errors.New("status " + resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, clientDocMax+1))
	if err != nil {
		return oauthClient{}, err
	}
	if len(body) > clientDocMax {
		return oauthClient{}, errors.New("document over 5 KB")
	}
	var doc struct {
		ClientID                string   `json:"client_id"`
		ClientName              string   `json:"client_name"`
		RedirectURIs            []string `json:"redirect_uris"`
		TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return oauthClient{}, errors.New("not JSON")
	}
	if doc.ClientID != id {
		return oauthClient{}, errors.New("client_id differs from the URL")
	}
	if doc.TokenEndpointAuthMethod != "" && doc.TokenEndpointAuthMethod != "none" {
		return oauthClient{}, errors.New("only public clients")
	}
	if len(doc.RedirectURIs) == 0 || len(doc.RedirectURIs) > 10 {
		return oauthClient{}, errors.New("one to ten redirect_uris")
	}
	for _, uri := range doc.RedirectURIs {
		if !redirectURIAllowed(uri) {
			return oauthClient{}, errors.New("a redirect URI that isn't allowed")
		}
	}
	return oauthClient{ID: id, Name: clientName(doc.ClientName, req.URL.Hostname()), RedirectURIs: doc.RedirectURIs}, nil
}

// publicHTTPClient connects to public addresses on port 443 only, never
// follows a redirect, keeps no connection open and gives up after 3 seconds. Every address a name resolves to is
// checked when it is dialled, so DNS can't point it inside afterwards.
func publicHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: clientDocTimeout, Control: func(_, address string, _ syscall.RawConn) error {
		return dialAllowed(address)
	}}
	return &http.Client{
		Timeout: clientDocTimeout,
		Transport: &http.Transport{
			// One connection per document: none stays open afterwards (#104).
			Proxy: nil, DialContext: dialer.DialContext, ForceAttemptHTTP2: true, DisableKeepAlives: true,
			TLSHandshakeTimeout: clientDocTimeout, ResponseHeaderTimeout: clientDocTimeout, MaxResponseHeaderBytes: 16 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// notPublic is the ranges IsGlobalUnicast lets through that are no public
// address of a web server: shared address space (RFC 6598), which carrier NAT
// and some clouds use inside, benchmarking, reserved and documentation
// ranges, and the IPv6 forms that carry an IPv4 address inside, which a
// gateway could turn into a private one (#112).
var notPublic = func() []netip.Prefix {
	var out []netip.Prefix
	for _, p := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"::/96", "::ffff:0:0:0/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/32", "2001:2::/48",
		"2001:10::/28", "2001:20::/28", "2001:db8::/32", "2002::/16", "3fff::/20", "fec0::/10",
	} {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}()

// dialAllowed is the fetcher's check of every address it dials: a public
// one, on port 443.
func dialAllowed(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !publicAddr(addr) {
		return errors.New("not a public address")
	}
	if port != "443" {
		return errors.New("only port 443")
	}
	return nil
}

func publicAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}

/* ---------- The consent page's API ---------- */

// authorizeRequest is a checked /oauth/authorize request.
type authorizeRequest struct {
	client      oauthClient
	redirectURI string
	state       string
	challenge   string
	resource    string
}

// errorRedirect is a request that is wrong in a way the client may hear
// about: the page sends the user back with this error.
type errorRedirect struct{ code, description string }

func (e errorRedirect) Error() string { return e.code }

// parseAuthorize checks an /oauth/authorize query. An unknown client or
// redirect URI is answered on the page itself, never with a redirect: that
// could send the user anywhere. Other mistakes come back as errorRedirect.
func (o *oauthServer) parseAuthorize(ctx context.Context, r *http.Request, q url.Values) (authorizeRequest, error) {
	account, _ := accountFrom(r)
	client, err := o.client(ctx, q.Get("client_id"), account.ID)
	if err != nil {
		return authorizeRequest{}, err
	}
	in := authorizeRequest{client: client, state: q.Get("state")}
	given := q.Get("redirect_uri")
	switch {
	case given == "" && len(client.RedirectURIs) == 1:
		in.redirectURI = client.RedirectURIs[0]
	case given != "" && slices.ContainsFunc(client.RedirectURIs, func(uri string) bool { return redirectURIMatches(uri, given) }):
		in.redirectURI = given
	default:
		return authorizeRequest{}, errOAuthRedirect
	}
	// Checked again: a client stored before a rule was added keeps its list (#112).
	if !redirectURIAllowed(in.redirectURI) {
		return authorizeRequest{}, errOAuthRedirect
	}
	if q.Get("response_type") != "code" {
		return in, errorRedirect{"unsupported_response_type", "response_type must be code"}
	}
	in.challenge = q.Get("code_challenge")
	if q.Get("code_challenge_method") != "S256" || len(in.challenge) != 43 {
		return in, errorRedirect{"invalid_request", "PKCE with code_challenge_method S256 is required"}
	}
	// One scope covers the account; a client asking for none or for others
	// gets that one.
	in.resource = o.resource(r)
	if resource := q.Get("resource"); resource != "" && strings.TrimSuffix(resource, "/") != in.resource {
		return in, errorRedirect{"invalid_target", "resource must be " + in.resource}
	}
	return in, nil
}

// backTo is the redirect URI with the answer's parameters, and iss (RFC 9207).
func (o *oauthServer) backTo(r *http.Request, in authorizeRequest, params url.Values) string {
	u, _ := url.Parse(in.redirectURI)
	q := u.Query()
	for key, values := range params {
		q[key] = values
	}
	if in.state != "" {
		q.Set("state", in.state)
	}
	q.Set("iss", o.issuer(r))
	u.RawQuery = q.Encode()
	return u.String()
}

func (o *oauthServer) registerRoutes(rt *routes) {
	// What the consent page shows, for the query it was opened with. A request
	// with a mistake shows it with a button back to the app, never a redirect
	// by itself: anyone can register an app that returns to their own site.
	rt.user("GET /api/oauth/authorize", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		in, err := o.parseAuthorize(r.Context(), r, r.URL.Query())
		if bad, ok := errors.AsType[errorRedirect](err); ok {
			writeJSON(w, map[string]string{"error_redirect": o.backTo(r, in, url.Values{"error": {bad.code}, "error_description": {bad.description}}),
				"client_name": in.client.Name, "redirect_host": redirectHost(in.redirectURI)})
			return
		}
		if err != nil {
			authorizeFailed(w, r, err)
			return
		}
		writeJSON(w, map[string]string{"client_name": in.client.Name, "redirect_host": redirectHost(in.redirectURI), "email": account.Email})
	})
	// Toestaan or Weigeren. The answer is where the page goes next.
	rt.user("POST /api/oauth/authorize", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		var body struct {
			Query string `json:"query"`
			Allow bool   `json:"allow"`
		}
		if !readBody(w, r, &body) {
			return
		}
		q, err := url.ParseQuery(strings.TrimPrefix(body.Query, "?"))
		if err != nil {
			authorizeFailed(w, r, errOAuthClient)
			return
		}
		in, err := o.parseAuthorize(r.Context(), r, q)
		if bad, ok := errors.AsType[errorRedirect](err); ok {
			writeJSON(w, map[string]string{"redirect": o.backTo(r, in, url.Values{"error": {bad.code}, "error_description": {bad.description}})})
			return
		}
		if err != nil {
			authorizeFailed(w, r, err)
			return
		}
		if !body.Allow {
			slog.Info("oauth denied", "user_id", account.ID, "client_id", in.client.ID)
			writeJSON(w, map[string]string{"redirect": o.backTo(r, in, url.Values{"error": {"access_denied"}})})
			return
		}
		code, err := randomToken("")
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		now := time.Now()
		// An app's grant outlives the session, so the session must have proved
		// it's the owner (#107), and a clean-up holding the account can't miss
		// it.
		err = o.st.WithReauth(r.Context(), account.ID, sessionHash(r), now, func(q *db.Queries, _ db.LockAccountRow) error {
			grant, err := q.CreateOAuthGrant(r.Context(), db.CreateOAuthGrantParams{
				UserID: account.ID, ClientID: in.client.ID, RedirectHost: redirectHost(in.redirectURI), Scope: oauthScope, Resource: in.resource, Now: now,
			})
			if err != nil {
				return err
			}
			// The client got a Toestaan: it is kept from now on.
			if err := q.TouchOAuthGrant(r.Context(), db.TouchOAuthGrantParams{Now: &now, ID: grant}); err != nil {
				return err
			}
			return q.CreateOAuthCode(r.Context(), db.CreateOAuthCodeParams{
				CodeHash: hashToken(code), GrantID: grant, RedirectUri: in.redirectURI, CodeChallenge: in.challenge, ExpiresAt: now.Add(oauthCodeLifetime),
			})
		})
		if errors.Is(err, store.ErrReauthNeeded) || errors.Is(err, store.ErrSessionEnded) {
			accountError(w, r, err)
			return
		}
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23503" {
			// The clean-up deleted the client, unused for a day, meanwhile.
			authorizeFailed(w, r, errOAuthClient)
			return
		}
		if err != nil {
			slog.Error("oauth authorize", "error", err)
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		slog.Info("oauth allowed", "user_id", account.ID, "client_id", in.client.ID)
		writeJSON(w, map[string]string{"redirect": o.backTo(r, in, url.Values{"code": {code}})})
	})
	// The apps the account let in, for Profiel, and Ontkoppelen.
	rt.user("GET /api/account/oauth-grants", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		rows, err := o.st.Queries.ListUserOAuthGrants(r.Context(), account.ID)
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		type grantView struct {
			ID           string     `json:"id"`
			Name         string     `json:"name"`
			RedirectHost string     `json:"redirect_host"`
			CreatedAt    time.Time  `json:"created_at"`
			LastUsedAt   *time.Time `json:"last_used_at"`
		}
		grants := make([]grantView, len(rows))
		for i, row := range rows {
			grants[i] = grantView{row.ID, clientName(row.Name, row.RedirectHost), row.RedirectHost, row.CreatedAt, row.LastUsedAt}
		}
		writeJSON(w, map[string]any{"grants": grants})
	})
	rt.user("POST /api/account/oauth-grants/{id}/revoke", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		if !emptyBody(w, r) {
			return
		}
		id := r.PathValue("id")
		if !UUIDPattern.MatchString(id) {
			apiError(w, r, http.StatusNotFound, errOAuthGrant)
			return
		}
		// Under the watches lock, with the link codes it could have made (#158).
		found, err := o.st.RevokeOAuthGrant(r.Context(), account.ID, id, time.Now())
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		if !found {
			apiError(w, r, http.StatusNotFound, errOAuthGrant)
			return
		}
		slog.Info("oauth grant revoked", "user_id", account.ID, "grant_id", id)
		writeJSON(w, map[string]string{"status": "revoked"})
	})
}

// busyError is errOAuthBusy with how long until the fetch would be allowed.
type busyError struct{ wait time.Duration }

func (e busyError) Error() string { return errOAuthBusy.Error() }
func (e busyError) Unwrap() error { return errOAuthBusy }

// retryAfter is the Retry-After of a busy err: its wait in whole seconds,
// rounded up, at least 1; an hour without one.
func retryAfter(err error) string {
	b, ok := errors.AsType[busyError](err)
	if !ok || b.wait <= 0 {
		return strconv.Itoa(int(clientFetchWindow / time.Second))
	}
	return strconv.FormatInt(int64(max((b.wait+time.Second-1)/time.Second, 1)), 10)
}

func authorizeFailed(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errOAuthClient) || errors.Is(err, errOAuthRedirect) {
		apiError(w, r, http.StatusBadRequest, err)
		return
	}
	if errors.Is(err, errOAuthBusy) {
		w.Header().Set("Retry-After", retryAfter(err))
		apiError(w, r, http.StatusTooManyRequests, err)
		return
	}
	slog.Error("oauth authorize", "error", err)
	apiError(w, r, 500, i18n.E("web.something_wrong"))
}

/* ---------- Tokens ---------- */

// formBody parses a form-encoded POST body of at most 16 KB.
func formBody(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		oauthError(w, http.StatusMethodNotAllowed, "invalid_request", "use POST")
		return false
	}
	if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media != "application/x-www-form-urlencoded" {
		oauthError(w, http.StatusBadRequest, "invalid_request", "send application/x-www-form-urlencoded")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "the body is not a valid form")
		return false
	}
	return true
}

// authenticate finds the calling client: by HTTP Basic or the form's
// client_id, with its secret if it has one. ok is false when the request is
// answered.
func (o *oauthServer) authenticate(w http.ResponseWriter, r *http.Request) (oauthClient, bool) {
	id, secret, basic := r.BasicAuth()
	if basic {
		// RFC 6749 2.3.1: both are form-encoded inside the header.
		id, _ = url.QueryUnescape(id)
		secret, _ = url.QueryUnescape(secret)
	} else {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	client, err := o.storedClient(r.Context(), id)
	if err == nil && client.SecretHash != nil && subtle.ConstantTimeCompare(hashToken(secret), client.SecretHash) != 1 {
		err = errOAuthClient
	}
	if errors.Is(err, errOAuthClient) {
		if basic {
			w.Header().Set("WWW-Authenticate", `Basic realm="marktplaats-monitor"`)
		}
		oauthError(w, http.StatusUnauthorized, "invalid_client", "unknown client or wrong secret")
		return oauthClient{}, false
	}
	if err != nil {
		slog.Error("oauth client", "error", err)
		oauthError(w, http.StatusInternalServerError, "server_error", "")
		return oauthClient{}, false
	}
	return client, true
}

func (o *oauthServer) token(w http.ResponseWriter, r *http.Request) {
	if !formBody(w, r) {
		return
	}
	client, ok := o.authenticate(w, r)
	if !ok {
		return
	}
	form, ctx, now := r.PostForm, r.Context(), time.Now()
	var grant, scope string
	// used marks the code or refresh token used, in the transaction that
	// stores the new tokens.
	var used func(q *db.Queries) error
	switch form.Get("grant_type") {
	case "authorization_code":
		code, err := o.st.Queries.GetOAuthCode(ctx, hashToken(form.Get("code")))
		if errors.Is(err, pgx.ErrNoRows) {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "unknown code")
			return
		}
		if err != nil {
			slog.Error("oauth token", "error", err)
			oauthError(w, http.StatusInternalServerError, "server_error", "")
			return
		}
		if code.ClientID != client.ID {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the code is for another client")
			return
		}
		if form.Get("redirect_uri") != "" && form.Get("redirect_uri") != code.RedirectUri {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "redirect_uri differs from the authorization request")
			return
		}
		// Before anything else ends the grant: only who has the verifier counts.
		if !pkceMatches(form.Get("code_verifier"), code.CodeChallenge) {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "code_verifier doesn't match the code_challenge")
			return
		}
		if code.UsedAt != nil {
			// A code used twice: someone else may have it. The tokens of its
			// first use stop working too (RFC 6749 4.1.2).
			o.dropGrant(ctx, code.GrantID, "code used twice")
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the code was used already")
			return
		}
		if !code.ExpiresAt.After(now) {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the code expired")
			return
		}
		if resource := form.Get("resource"); resource != "" && strings.TrimSuffix(resource, "/") != code.Resource {
			oauthError(w, http.StatusBadRequest, "invalid_target", "resource must be "+code.Resource)
			return
		}
		used = func(q *db.Queries) error {
			n, err := q.UseOAuthCode(ctx, db.UseOAuthCodeParams{Now: &now, CodeHash: hashToken(form.Get("code"))})
			if err == nil && n == 0 {
				err = errUsedTwice
			}
			return err
		}
		grant, scope = code.GrantID, code.Scope
	case "refresh_token":
		hash := hashToken(form.Get("refresh_token"))
		old, err := o.st.Queries.GetOAuthRefreshToken(ctx, hash)
		if errors.Is(err, pgx.ErrNoRows) {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "unknown refresh token")
			return
		}
		if err != nil {
			slog.Error("oauth token", "error", err)
			oauthError(w, http.StatusInternalServerError, "server_error", "")
			return
		}
		if old.ClientID != client.ID {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the refresh token is for another client")
			return
		}
		// Rotation: a refresh token works once. Used again later, someone
		// else may have it, so the whole grant ends (OAuth 2.1 4.3.1). Right
		// after its first use it is the client itself, which lost the answer
		// or refreshed twice at once: it gets a fresh pair too, and the refresh
		// token of the first use stops working, so there is never a second chain
		// (#108).
		if old.UsedAt != nil && old.UsedAt.Before(now.Add(-oauthReuseGrace)) {
			o.dropGrant(ctx, old.GrantID, reuseReason(*old.UsedAt))
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the refresh token was used already")
			return
		}
		if old.UsedAt == nil && !old.ExpiresAt.After(now) {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the refresh token expired")
			return
		}
		used = func(q *db.Queries) error {
			// Read again under the grant's lock: a refresh that held it may
			// have retired this token meanwhile (#108).
			current, err := q.GetOAuthRefreshToken(ctx, hash)
			if errors.Is(err, pgx.ErrNoRows) {
				return errGrantGone
			}
			if err != nil {
				return err
			}
			if current.UsedAt != nil && current.UsedAt.Before(now.Add(-oauthReuseGrace)) {
				return errTokenReused{reuseReason(*current.UsedAt)}
			}
			_, err = q.UseOAuthToken(ctx, db.UseOAuthTokenParams{Now: &now, TokenHash: hash})
			return err
		}
		grant, scope = old.GrantID, old.Scope
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "grant_type must be authorization_code or refresh_token")
		return
	}

	access, err1 := randomToken(oauthAccessPrefix)
	refresh, err2 := randomToken(oauthRefreshPrefix)
	if err1 != nil || err2 != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	_ = o.st.Queries.DeleteOldOAuth(ctx, db.DeleteOldOAuthParams{Now: now, GrantBefore: now.Add(-time.Hour)})
	err := pgx.BeginFunc(ctx, o.st.DB, func(tx pgx.Tx) error {
		q := o.st.Queries.WithTx(tx)
		if n, err := q.LockOAuthGrant(ctx, grant); err != nil {
			return err
		} else if n == 0 {
			return errGrantGone
		}
		// Marked used with the new tokens: a failed insert leaves the code
		// or refresh token as it was, for the client's retry.
		if err := used(q); err != nil {
			return err
		}
		if err := q.RetireOAuthRefreshTokens(ctx, grant); err != nil {
			return err
		}
		if err := q.CreateOAuthToken(ctx, db.CreateOAuthTokenParams{TokenHash: hashToken(access), GrantID: grant, Kind: "access", ExpiresAt: now.Add(oauthAccessLifetime)}); err != nil {
			return err
		}
		return q.CreateOAuthToken(ctx, db.CreateOAuthTokenParams{TokenHash: hashToken(refresh), GrantID: grant, Kind: "refresh", ExpiresAt: now.Add(oauthRefreshIdle)})
	})
	if errors.Is(err, errGrantGone) {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the grant ended")
		return
	}
	if reused, ok := errors.AsType[errTokenReused](err); ok {
		o.dropGrant(ctx, grant, reused.reason)
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the refresh token was used already")
		return
	}
	if errors.Is(err, errUsedTwice) {
		o.dropGrant(ctx, grant, "code used twice")
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the code was used already")
		return
	}
	if err != nil {
		slog.Error("oauth token", "error", err)
		oauthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Pragma", "no-cache")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": access, "token_type": "Bearer", "expires_in": int(oauthAccessLifetime / time.Second),
		"refresh_token": refresh, "scope": scope,
	})
}

// dropGrant ends a grant whose code or refresh token came back after use.
// An error means the grant still works.
func (o *oauthServer) dropGrant(ctx context.Context, grant, why string) error {
	slog.Warn("oauth grant revoked", "grant_id", grant, "reason", why)
	err := o.st.DropOAuthGrant(ctx, grant, time.Now())
	if err != nil {
		slog.Error("oauth grant revoke", "error", err)
	}
	return err
}

// pkceMatches checks a code_verifier against an S256 code_challenge (RFC 7636).
func pkceMatches(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(challenge)) == 1
}

// revoke ends the grant behind a token (RFC 7009). The answer is the same
// for a token it doesn't know.
func (o *oauthServer) revoke(w http.ResponseWriter, r *http.Request) {
	if !formBody(w, r) {
		return
	}
	client, ok := o.authenticate(w, r)
	if !ok {
		return
	}
	row, err := o.st.Queries.OAuthTokenGrant(r.Context(), hashToken(r.PostForm.Get("token")))
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "")
		return
	}
	// A revoke that didn't happen says so, so the client tries again (#158).
	if err == nil && row.ClientID == client.ID && o.dropGrant(r.Context(), row.GrantID, "revoked by the client") != nil {
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "")
		return
	}
	w.WriteHeader(http.StatusOK)
}

/* ---------- /mcp ---------- */

// accessAccount is the account behind an OAuth access token, for mcp.go, and
// the grant it belongs to. It is nil, "", nil for a token that doesn't work
// (any more).
func (o *oauthServer) accessAccount(ctx context.Context, r *http.Request, token string) (*store.Account, string, error) {
	now := time.Now()
	row, err := o.st.Queries.OAuthAccessAccount(ctx, db.OAuthAccessAccountParams{TokenHash: hashToken(token), Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	// Only tokens for this /mcp (the audience).
	if row.Resource != o.resource(r) {
		return nil, "", nil
	}
	if row.LastUsedAt == nil || row.LastUsedAt.Before(now.Add(-time.Minute)) {
		if err := o.st.Queries.TouchOAuthGrant(ctx, db.TouchOAuthGrantParams{Now: &now, ID: row.GrantID}); err != nil {
			return nil, "", err
		}
	}
	return &store.Account{ID: row.ID, Email: row.Email, Role: store.RoleUser, Language: i18n.Lang(row.Language)}, row.GrantID, nil
}
