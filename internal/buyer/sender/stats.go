package sender

import (
	"fmt"
	"slices"
	"strings"
	"sync"
)

// counter counts since the process started, by label values joined with ",".
type counter struct {
	mu sync.Mutex
	n  map[string]int64
}

func (c *counter) add(labels ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n == nil {
		c.n = map[string]int64{}
	}
	c.n[strings.Join(labels, ",")]++
}

func (c *counter) snapshot() map[string]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]int64, len(c.n))
	for k, v := range c.n {
		out[k] = v
	}
	return out
}

var (
	// actionsTotal: kind (message, bid, withdraw_bid), result (sent, failed, stopped, capped).
	actionsTotal counter
	// readsTotal: result (ok, failed), one per account read.
	readsTotal counter
	// bidChangesTotal: change (outbid, gone).
	bidChangesTotal counter
)

// FormatMetrics writes the sender's counters in Prometheus' text format, for
// /metrics. Every label set seen since the start is written.
func FormatMetrics() string {
	var b strings.Builder
	write := func(name, help string, c *counter, labels ...string) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s counter\n", name, help, name)
		snap := c.snapshot()
		keys := make([]string, 0, len(snap))
		for k := range snap {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			values := strings.Split(k, ",")
			pairs := make([]string, len(labels))
			for i, l := range labels {
				pairs[i] = fmt.Sprintf("%s=%q", l, values[i])
			}
			fmt.Fprintf(&b, "%s{%s} %d\n", name, strings.Join(pairs, ","), snap[k])
		}
	}
	write("mm_buyer_actions_total", "Actions the AI buyer did on Marktplaats since the start, by kind and result.", &actionsTotal, "kind", "result")
	write("mm_buyer_inbox_reads_total", "Inbox reads of an account since the start, by result.", &readsTotal, "result")
	write("mm_buyer_bid_changes_total", "Changes to the account's own bid seen since the start: outbid or gone.", &bidChangesTotal, "change")
	return b.String()
}
