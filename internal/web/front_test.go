package web

import (
	"crypto/tls"
	"net/http/httptest"
	"testing"
)

func TestClientIPTrustsOnlyTheProxy(t *testing.T) {
	t.Setenv("APP_HOSTS", "Deals.Example.com")
	t.Setenv("APP_TRUSTED_PROXIES", "172.18.0.0/16, 10.0.0.5")
	f, err := frontFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, remote, forwarded, want string
	}{
		{"direct client", "203.0.113.9:5000", "", "203.0.113.9"},
		{"direct client faking the header", "203.0.113.9:5000", "198.51.100.1", "203.0.113.9"},
		{"through the proxy", "172.18.0.2:4000", "198.51.100.7", "198.51.100.7"},
		{"made-up hops before the real one", "172.18.0.2:4000", "1.2.3.4, 198.51.100.7", "198.51.100.7"},
		{"two trusted proxies", "172.18.0.2:4000", "198.51.100.7, 10.0.0.5", "198.51.100.7"},
		{"proxy without the header", "172.18.0.2:4000", "", "172.18.0.2"},
		{"garbage in the header", "172.18.0.2:4000", "not-an-ip", "172.18.0.2"},
		{"IPv4 in IPv6", "[::ffff:172.18.0.2]:4000", "198.51.100.7", "198.51.100.7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "http://localhost/", nil)
			r.RemoteAddr = tc.remote
			if tc.forwarded != "" {
				r.Header.Set("X-Forwarded-For", tc.forwarded)
			}
			if got := f.clientIP(r); got != tc.want {
				t.Fatalf("clientIP = %q, want %q", got, tc.want)
			}
		})
	}
	r := httptest.NewRequest("GET", "http://localhost/", nil)
	r.Header.Set("X-Forwarded-Proto", "https")
	r.RemoteAddr = "203.0.113.9:5000"
	if f.https(r) {
		t.Fatal("a client set HTTPS itself")
	}
	r.RemoteAddr = "172.18.0.2:4000"
	if !f.https(r) {
		t.Fatal("HTTPS through the proxy not seen")
	}
	r.Header.Del("X-Forwarded-Proto")
	r.TLS = &tls.ConnectionState{}
	if !f.https(r) {
		t.Fatal("direct HTTPS not seen")
	}
	for host, want := range map[string]bool{"localhost:8080": true, "[::1]:8080": true, "deals.example.com": true, "DEALS.example.com:443": true, "evil.example": false} {
		if f.allowedHost(host) != want {
			t.Errorf("allowedHost(%q) = %v", host, !want)
		}
	}
	t.Setenv("APP_TRUSTED_PROXIES", "caddy")
	if _, err := frontFromEnv(); err == nil {
		t.Fatal("a host name accepted as a trusted proxy")
	}
}

func TestOnlyAllowedHostsReachTheApp(t *testing.T) {
	m := testManager(t)
	t.Setenv("APP_HOSTS", "deals.example.com")
	h := AppHandler(m)
	for host, want := range map[string]int{"localhost": 200, "deals.example.com": 200, "evil.example": 403} {
		r := httptest.NewRequest("GET", "http://"+host+"/healthz", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%s: %d, want %d", host, w.Code, want)
		}
	}
}
