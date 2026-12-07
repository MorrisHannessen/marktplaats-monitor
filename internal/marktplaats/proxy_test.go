package marktplaats

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestParseProxy(t *testing.T) {
	for raw, want := range map[string]string{
		"":                                  "direct",
		"http://proxy.example:8080":         "http://proxy.example:8080",
		"http://user:SECRET@10.0.0.2:3128/": "http://10.0.0.2:3128",
		"https://user:SECRET@proxy.example": "https://proxy.example",
		"socks5h://user:SECRET@[::1]:1080":  "socks5h://[::1]:1080",
	} {
		proxy, err := ParseProxy(raw)
		if err != nil {
			t.Errorf("%q rejected: %v", raw, err)
		} else if got := ProxyLabel(proxy); got != want {
			t.Errorf("ProxyLabel(%q) = %q, want %q", raw, got, want)
		}
	}
	for _, raw := range []string{
		"proxy.example:8080",
		"ftp://user:SECRET@proxy.example",
		"http://",
		"http://user:SECRET@proxy.example/path",
		"http://user:SECRET@proxy.example?x=1",
		"http://user:SEC%ZZRET@proxy.example",
		"http://user:SECRET@proxy.example:port",
		"http://user:SECRET@proxy.example:0",
		"http://user:SECRET@proxy.example:65536",
		" http://user:SECRET@proxy.example",
	} {
		_, err := ParseProxy(raw)
		if err == nil {
			t.Errorf("%q accepted", raw)
		} else if strings.Contains(err.Error(), "SEC") {
			t.Errorf("%q: error repeats the password: %v", raw, err)
		}
	}
}

// proxyWithCredentials is the proxy at address, with a user name and the
// password SECRET.
func proxyWithCredentials(t *testing.T, address string) *url.URL {
	t.Helper()
	proxy, err := ParseProxy("http://scraper:SECRET@" + address)
	if err != nil {
		t.Fatal(err)
	}
	return proxy
}

var wantProxyAuth = "Basic " + base64.StdEncoding.EncodeToString([]byte("scraper:SECRET"))

// Marktplaats is https: the client asks the proxy for a tunnel (CONNECT) with
// the credentials, and talks TLS to Marktplaats through it.
func TestRequestsTunnelThroughTheProxy(t *testing.T) {
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" {
			t.Error("proxy credentials reached Marktplaats")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true}`)
	}))
	defer target.Close()
	var tunnelled, auth string
	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tunnelled, auth = r.Method+" "+r.Host, r.Header.Get("Proxy-Authorization")
		upstream, err := net.Dial("tcp", r.Host)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer upstream.Close()
		// Take the connection over before answering, and read through the
		// buffered reader: the client starts its TLS handshake as soon as
		// it sees the 200, and bytes the server has already buffered would
		// otherwise be lost. This is what a real proxy does.
		client, buffered, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer client.Close()
		if _, err := io.WriteString(client, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
			return
		}
		go io.Copy(upstream, buffered)
		io.Copy(client, upstream)
	}))
	defer proxyServer.Close()
	client := NewProxyClient(proxyWithCredentials(t, proxyServer.Listener.Addr().String()))
	client.Transport.(*proxyTransport).TLSClientConfig = target.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	var result struct{ OK bool }
	if err := RequestJSON(context.Background(), client, http.MethodGet, target.URL+"/lrp/api/search", nil, &result); err != nil || !result.OK {
		t.Fatal(result, err)
	}
	if want := "CONNECT " + target.Listener.Addr().String(); tunnelled != want || auth != wantProxyAuth {
		t.Fatalf("proxy got %q with %q, want %q with the credentials", tunnelled, auth, want)
	}
}

// A refusal from the proxy delays the scraper, saying why, instead of
// stopping it as a refusal from Marktplaats would. The stored error, which
// every account can see, names neither the proxy nor its password.
func TestProxyRefusingConnectDelays(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusProxyAuthRequired: "the scraper's proxy refused its user name or password (HTTP 407)",
		http.StatusBadGateway:        "the scraper's proxy refused the request (HTTP 502)",
	} {
		var auth string
		proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			auth = r.Header.Get("Proxy-Authorization")
			w.WriteHeader(status)
		}))
		var result any
		err := RequestJSON(context.Background(), NewProxyClient(proxyWithCredentials(t, proxyServer.Listener.Addr().String())), http.MethodGet, searchEndpoint, nil, &result)
		proxyServer.Close()
		requestErr, ok := errors.AsType[*RequestError](err)
		if !ok || requestErr.Stop || requestErr.RetryAfter <= 0 || err.Error() != want {
			t.Errorf("HTTP %d: %#v", status, err)
		}
		if auth != wantProxyAuth {
			t.Errorf("HTTP %d: proxy got credentials %q", status, auth)
		}
	}
}

// brokenProxy accepts connections and closes them at once, or with hang
// keeps them open without a word: a proxy that is there but does not work.
func brokenProxy(t *testing.T, hang bool) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		var open []net.Conn
		defer func() {
			for _, conn := range open {
				conn.Close()
			}
		}()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			if hang {
				open = append(open, conn)
			} else {
				conn.Close()
			}
		}
	}()
	return listener.Addr().String()
}

// A proxy that does not answer delays the scraper, as a network failure does,
// on every kind of request; the error says the proxy failed, also when the
// client gave up waiting for it.
func TestProxyWithoutAnswerDelays(t *testing.T) {
	for _, hang := range []bool{false, true} {
		client := NewProxyClient(proxyWithCredentials(t, brokenProxy(t, hang)))
		client.Timeout = 300 * time.Millisecond
		const want = "request through the scraper's proxy failed or timed out"
		var result any
		err := RequestJSON(context.Background(), client, http.MethodGet, searchEndpoint, nil, &result)
		requestErr, ok := errors.AsType[*RequestError](err)
		if !ok || requestErr.Stop || requestErr.RetryAfter <= 0 || err.Error() != want {
			t.Fatalf("hang %v: %#v", hang, err)
		}
		m := &MarktplaatsInspector{HTTP: client}
		_, photoErr := m.Photo(context.Background(), "//images.marktplaats.com/api/v1/l/images/aa?rule=ecg_mp_eps$_#.jpg", "82")
		_, pageErr := m.CheckListing(context.Background(), scamProduct(""))
		for _, err := range []error{photoErr, pageErr} {
			if err == nil || err.Error() != want || errors.Is(err, ErrListingUnreadable) {
				t.Errorf("hang %v: %v", hang, err)
			}
		}
	}
}

func TestNoProxyKeepsTheDefaultClient(t *testing.T) {
	if NewProxyClient(nil).Transport != nil {
		t.Fatal("no proxy changed the transport")
	}
}
