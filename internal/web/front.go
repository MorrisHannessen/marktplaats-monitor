package web

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"

	"marktplaats-monitor/internal/mail"
)

// front is what the web app knows about how browsers reach it: the host
// names they may use, the reverse proxies (Caddy) whose X-Forwarded-For
// and X-Forwarded-Proto it trusts, and the site's own address.
type front struct {
	hosts   map[string]bool
	proxies []netip.Prefix
	// site is APP_URL without a trailing slash, such as
	// https://marktplaats-monitor.com, or "" when it isn't set. Links in
	// emails start with it, never with a request's Host header (#16).
	site string
	// contact is CONTACT_EMAIL, where the question form on the homepage
	// sends its messages, or "" when it isn't set.
	contact string
}

// frontFromEnv reads APP_HOSTS (host names besides localhost, comma
// separated), APP_TRUSTED_PROXIES (IP addresses or CIDR ranges), APP_URL and
// CONTACT_EMAIL.
func frontFromEnv() (front, error) {
	f := front{hosts: map[string]bool{"localhost": true, "127.0.0.1": true, "::1": true}}
	for _, host := range strings.Split(os.Getenv("APP_HOSTS"), ",") {
		if host = strings.ToLower(strings.TrimSpace(host)); host != "" {
			f.hosts[host] = true
		}
	}
	for _, value := range strings.Split(os.Getenv("APP_TRUSTED_PROXIES"), ",") {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			addr, addrErr := netip.ParseAddr(value)
			if addrErr != nil {
				return f, fmt.Errorf("APP_TRUSTED_PROXIES: %q is not an IP address or CIDR range", value)
			}
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}
		f.proxies = append(f.proxies, prefix.Masked())
	}
	site, err := SiteFromEnv()
	f.site = site
	if err != nil {
		return f, err
	}
	f.contact, err = mail.ContactFromEnv()
	return f, err
}

// SiteFromEnv reads APP_URL: the site's address, http or https, with no path,
// query or fragment, and without a trailing slash. "" when it isn't set.
func SiteFromEnv() (string, error) {
	value := strings.TrimRight(strings.TrimSpace(os.Getenv("APP_URL")), "/")
	if value == "" {
		return "", nil
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", fmt.Errorf("APP_URL must be the site's address, such as https://example.com, without a path")
	}
	return value, nil
}

// CheckEnv reports a bad APP_TRUSTED_PROXIES, APP_URL or CONTACT_EMAIL before
// the server starts.
func CheckEnv() error {
	_, err := frontFromEnv()
	return err
}

// origin is the site's address: APP_URL, or else the scheme and host the
// request came in on (allowed by APP_HOSTS), as on a computer without APP_URL.
func (f front) origin(r *http.Request) string {
	if f.site != "" {
		return f.site
	}
	scheme := "http"
	if f.https(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (f front) allowedHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return f.hosts[strings.ToLower(strings.Trim(host, "[]"))]
}

// fromAgentOrUs reports whether a request to /agent/* or /mcp may go on,
// whatever its method (#113). An agent sends neither Origin nor
// Sec-Fetch-Site. A browser says whether the page is ours with
// Sec-Fetch-Site; without it, its Origin must be the very origin the request
// came to: scheme, host and port (APP_URL, or the scheme and Host it came
// in on), on one of our hosts. Another port on localhost, or http next to
// https, is another site.
func (f front) fromAgentOrUs(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return true
	case "same-site", "cross-site":
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || !f.allowedHost(u.Host) {
		return false
	}
	scheme := "http"
	if f.https(r) {
		scheme = "https"
	}
	return strings.EqualFold(origin, f.origin(r)) || strings.EqualFold(origin, scheme+"://"+r.Host)
}

func (f front) trusted(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, prefix := range f.proxies {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// limitKey is the client as the sign-in and sign-up limits count it: its
// IPv4 address, or the /64 of its IPv6 address, which one subscriber
// usually gets whole.
func limitKey(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	if addr = addr.Unmap(); addr.Is4() {
		return addr.String()
	}
	prefix, _ := addr.Prefix(64)
	return prefix.String()
}

// wideKey is a client's wider network: its IPv4 address, or the /48 of its
// IPv6 address. Providers hand out a /56 or a /48, so one person can rotate
// through many /64s (#102, #110).
func wideKey(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	if addr = addr.Unmap(); addr.Is4() {
		return addr.String()
	}
	prefix, _ := addr.Prefix(48)
	return prefix.String()
}

// limitKeys are the counters a limit uses for ip, with how many each allows
// when the limit per client is perClient: the client (limitKey) and, over
// IPv6, its /48, which allows wideFactor times as many. People who share a
// /48 aren't locked out by one of them, and one person can't rotate /64s.
func limitKeys(ip string, perClient int) []limitCounter {
	keys := []limitCounter{{limitKey(ip), perClient}}
	if wide := wideKey(ip); wide != keys[0].key {
		keys = append(keys, limitCounter{wide, perClient * wideFactor})
	}
	return keys
}

// wideFactor is how many times the per-client limit a /48 gets.
const wideFactor = 6

type limitCounter struct {
	key string
	max int
}

func remoteAddr(r *http.Request) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	return addr.Unmap(), err == nil
}

// fromProxy reports whether the request came through a trusted proxy.
func (f front) fromProxy(r *http.Request) bool {
	addr, ok := remoteAddr(r)
	return ok && f.trusted(addr)
}

// clientIP is the address of the browser. Behind a trusted proxy it is the
// last address in X-Forwarded-For that is not a trusted proxy itself; the
// ones before it could be made up by the client.
func (f front) clientIP(r *http.Request) string {
	addr, ok := remoteAddr(r)
	if !ok {
		return r.RemoteAddr
	}
	if !f.trusted(addr) {
		return addr.String()
	}
	hops := []string{}
	for _, header := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(header, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		if hop = hop.Unmap(); !f.trusted(hop) {
			return hop.String()
		}
		addr = hop
	}
	return addr.String()
}

// https reports whether the browser used HTTPS: directly, or to a trusted
// proxy that says so.
func (f front) https(r *http.Request) bool {
	return r.TLS != nil || f.fromProxy(r) && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}
