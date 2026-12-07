package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// metricsRetry is the wait between two tries to listen for /metrics, and
// between two checks of the address; metricsListen is how a try listens, and
// metricsResolve how a name becomes this container's address.
var (
	metricsRetry   = 10 * time.Second
	metricsListen  = listenLocal
	metricsResolve = func(ctx context.Context, address string) (string, error) {
		return localAddress(ctx, address, net.DefaultResolver.LookupHost, net.InterfaceAddrs)
	}
)

// serveMetrics serves /metrics on address once it can listen there, trying
// again every metricsRetry until the server shuts down or ctx ends: also when
// serving fails, or the name's address changes (a container that joined the
// network again). A failure never stops the app: the alert on missing app
// data tells (#115).
//
// It reads metricsRetry, metricsListen and metricsResolve once, at the start.
func serveMetrics(ctx context.Context, server *http.Server, address string) {
	retry, listen, resolve := metricsRetry, metricsListen, metricsResolve
	for try := 0; ; try++ {
		listener, err := listen(ctx, address)
		if err == nil {
			slog.Info("metrics ready", "address", listener.Addr().String())
			stop := watchMetricsAddress(ctx, listener, address, retry, resolve)
			err = server.Serve(listener)
			stop()
			if errors.Is(err, http.ErrServerClosed) {
				return
			}
			slog.Warn("metrics server: listening again", "error", err)
			try = -1
		} else if try == 0 {
			slog.Error("listen for metrics: trying again", "address", address, "error", err)
		} else {
			slog.Warn("listen for metrics", "address", address, "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
	}
}

// watchMetricsAddress closes listener when address, a name, comes to mean
// another address of this container, so serveMetrics listens again, checking
// every retry with resolve. The returned stop ends the watch and returns once
// it has ended.
func watchMetricsAddress(ctx context.Context, listener net.Listener, address string, retry time.Duration, resolve func(context.Context, string) (string, error)) (stop func()) {
	host, _, err := net.SplitHostPort(address)
	if err != nil || host == "" || net.ParseIP(host) != nil {
		return func() {}
	}
	done := make(chan struct{})
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-time.After(retry):
			}
			if resolved, err := resolve(ctx, address); err == nil && resolved != listener.Addr().String() {
				slog.Warn("metrics address changed: listening again", "from", listener.Addr().String(), "to", resolved)
				listener.Close()
				return
			}
		}
	}()
	return func() {
		close(done)
		<-ended
	}
}

// listenLocal listens on address. A host name, such as the app's alias on
// the monitoring network, is resolved to the one of its addresses that is
// this container's own, so the port isn't open on its other networks.
func listenLocal(ctx context.Context, address string) (net.Listener, error) {
	resolved, err := metricsResolve(ctx, address)
	if err != nil {
		return nil, err
	}
	return net.Listen("tcp", resolved)
}

// localAddress is address with a host name replaced by the first of its
// addresses that lookup gives and one of this machine's interfaces has.
// An empty host or an IP stays as it is.
func localAddress(ctx context.Context, address string, lookup func(context.Context, string) ([]string, error), interfaces func() ([]net.Addr, error)) (string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", err
	}
	if host == "" || net.ParseIP(host) != nil {
		return address, nil
	}
	ips, err := lookup(ctx, host)
	if err != nil {
		return "", err
	}
	own, err := interfaces()
	if err != nil {
		return "", err
	}
	for _, ip := range ips {
		for _, a := range own {
			if n, ok := a.(*net.IPNet); ok && n.IP.Equal(net.ParseIP(ip)) {
				return net.JoinHostPort(ip, port), nil
			}
		}
	}
	return "", fmt.Errorf("%s gives %v, none of them this machine's", host, ips)
}
