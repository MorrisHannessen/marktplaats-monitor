// Package clientfetch counts the fetches of OAuth client metadata documents
// that the web app refused while an app waited (#104, #121), for /metrics.
// It imports nothing of this project, so both the web app and the metrics
// handler can use it.
package clientfetch

import (
	"fmt"
	"strings"
	"sync/atomic"
)

// The reasons a fetch is refused. One refusal can have several.
const (
	// Failed: the URL failed a moment ago.
	Failed = "failed"
	// Account: the account fetched its hourly number.
	Account = "account"
	// Total: everyone together fetched the hourly total of this web copy.
	Total = "total"
)

var reasons = []string{Failed, Account, Total}

var refused [3]atomic.Int64

// Refused counts a refusal for reason.
func Refused(reason string) {
	for i, r := range reasons {
		if r == reason {
			refused[i].Add(1)
		}
	}
}

// FormatMetrics writes the refusals since the start in Prometheus' text
// format. Every reason is written, 0 too, so an alert on its growth works
// from the start.
func FormatMetrics() string {
	var b strings.Builder
	const name = "mm_oauth_client_fetches_refused_total"
	fmt.Fprintf(&b, "# HELP %s OAuth apps that had to wait since the start because a limit refused their client document, by every limit it hit.\n# TYPE %s counter\n", name, name)
	for i, r := range reasons {
		fmt.Fprintf(&b, "%s{reason=%q} %d\n", name, r, refused[i].Load())
	}
	return b.String()
}
