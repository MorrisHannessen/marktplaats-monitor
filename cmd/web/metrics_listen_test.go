package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestMetricsListenOnTheOwnAddressOnly(t *testing.T) {
	lookup := func(_ context.Context, host string) ([]string, error) {
		switch host {
		case "app-metrics":
			return []string{"10.9.0.7", "172.20.0.3"}, nil
		case "elsewhere":
			return []string{"10.9.0.8"}, nil
		}
		return nil, errors.New("no such host")
	}
	interfaces := func() ([]net.Addr, error) {
		return []net.Addr{
			&net.IPNet{IP: net.ParseIP("127.0.0.1"), Mask: net.CIDRMask(8, 32)},
			&net.IPNet{IP: net.ParseIP("172.20.0.3"), Mask: net.CIDRMask(16, 32)},
		}, nil
	}
	for address, want := range map[string]string{
		":9101":            ":9101",
		"127.0.0.1:9101":   "127.0.0.1:9101",
		"app-metrics:9101": "172.20.0.3:9101",
		"elsewhere:9101":   "",
		"nowhere:9101":     "",
	} {
		got, err := localAddress(t.Context(), address, lookup, interfaces)
		if got != want || (want == "") != (err != nil) {
			t.Errorf("%s: %q %v, want %q", address, got, err, want)
		}
	}
}

// A listen that fails is tried again until it works, and then serves; a
// changed address listens again; Shutdown ends it, and so does the app's end.
func TestServeMetricsTriesAgain(t *testing.T) {
	savedRetry, savedListen, savedResolve := metricsRetry, metricsListen, metricsResolve
	t.Cleanup(func() { metricsRetry, metricsListen, metricsResolve = savedRetry, savedListen, savedResolve })
	metricsRetry = time.Millisecond
	var tries atomic.Int32
	var resolved atomic.Value
	resolved.Store("")
	metricsResolve = func(context.Context, string) (string, error) { return resolved.Load().(string), nil }
	listening := make(chan string, 4)
	metricsListen = func(ctx context.Context, address string) (net.Listener, error) {
		if tries.Add(1) < 3 {
			return nil, errors.New("no such host")
		}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err == nil {
			resolved.Store(listener.Addr().String())
			listening <- listener.Addr().String()
		}
		return listener, err
	}
	server := &http.Server{Handler: http.NotFoundHandler()}
	done := make(chan struct{})
	go func() {
		serveMetrics(t.Context(), server, "app-metrics:9101")
		close(done)
	}()
	served := func() {
		t.Helper()
		select {
		case address := <-listening:
			response, err := http.Get("http://" + address + "/")
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			if response.StatusCode != http.StatusNotFound {
				t.Fatal(response.Status)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("not listening after %d tries", tries.Load())
		}
	}
	served()
	if n := tries.Load(); n != 3 {
		t.Fatalf("%d tries, want 3", n)
	}
	// The name now means another address: it listens again, and serves.
	resolved.Store("127.0.0.1:1")
	served()
	if err := server.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still serving after Shutdown")
	}

	// Never works: the tries stop when the app does.
	metricsListen = func(context.Context, string) (net.Listener, error) { return nil, errors.New("no such host") }
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() {
		serveMetrics(ctx, &http.Server{}, "app-metrics:9101")
		close(stopped)
	}()
	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the tries didn't stop with the app")
	}
}
