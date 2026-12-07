package marktplaats

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"marktplaats-monitor/internal/i18n"
)

// ParseProxy reads a scraper's PROXY_URL: scheme://[user:password@]host[:port]
// with scheme http, https, socks5 or socks5h. Empty means no proxy of its own.
// Errors never repeat the value, which may hold the proxy's password.
func ParseProxy(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("PROXY_URL is not a valid URL; percent-encode special characters in the user name and password")
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, errors.New("PROXY_URL must start with http://, https://, socks5:// or socks5h://")
	}
	if u.Hostname() == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("PROXY_URL must be scheme://[user:password@]host[:port], without a path")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return nil, errors.New("PROXY_URL has a port outside 1 to 65535")
		}
	}
	return u, nil
}

// ProxyLabel names the proxy NewProxyClient(proxy) uses for Marktplaats,
// without its user name and password, for the startup log. With no proxy of
// its own that is HTTPS_PROXY, when set, or "direct".
func ProxyLabel(proxy *url.URL) string {
	if proxy != nil {
		return proxy.Scheme + "://" + proxy.Host
	}
	if env, err := http.ProxyFromEnvironment(&http.Request{URL: &url.URL{Scheme: "https", Host: "www.marktplaats.nl"}}); err == nil && env != nil {
		return env.Scheme + "://" + env.Host + " (HTTPS_PROXY)"
	}
	return "direct"
}

// NewProxyClient is NewHTTPClient with every request sent through proxy. A nil
// proxy gives NewHTTPClient itself, which honours HTTP_PROXY and HTTPS_PROXY.
func NewProxyClient(proxy *url.URL) *http.Client {
	client := NewHTTPClient()
	if proxy == nil {
		return client
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = http.ProxyURL(proxy)
	// Marktplaats is https, so an http(s) proxy answers a CONNECT first; keep
	// its status, so a wrong password reads as one.
	transport.OnProxyConnectResponse = func(_ context.Context, _ *url.URL, _ *http.Request, response *http.Response) error {
		if response.StatusCode != http.StatusOK {
			return &proxyRefused{status: response.StatusCode}
		}
		return nil
	}
	client.Transport = &proxyTransport{transport}
	return client
}

// proxyTransport marks a client that goes through the scraper's own proxy.
type proxyTransport struct{ *http.Transport }

type proxyRefused struct{ status int }

func (e *proxyRefused) Error() string { return fmt.Sprintf("proxy answered HTTP %d", e.status) }

// requestFailed says why a request got no answer, for logs and the stored
// last error, which every signed-in account can see: it never includes err
// itself (a url.Error repeats the request URL, which may hold a token), nor
// the proxy's address.
func requestFailed(client *http.Client, err error, fallback *i18n.Error) *i18n.Error {
	if _, ok := client.Transport.(*proxyTransport); !ok {
		return fallback
	}
	if refused, ok := errors.AsType[*proxyRefused](err); ok {
		if refused.status == http.StatusProxyAuthRequired {
			return i18n.E("marktplaats.proxy_auth_refused", refused.status)
		}
		return i18n.E("marktplaats.proxy_refused", refused.status)
	}
	return i18n.E("marktplaats.proxy_failed")
}
