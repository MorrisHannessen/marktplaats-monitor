package monitor

import (
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// Admins have no limit on their products and manage the shared Telegram bot,
// AI and Marktplaats connections. A normal account follows one product at
// a time (#15), and swaps it for another; it only sees its own.
const accountWatchLimit = 1

// ErrWatchLimit means a normal account is at its limit of products. The web
// app answers it with the product it follows, so the app can offer a swap.
var ErrWatchLimit = i18n.E("watch.account_limit")

// WatchLimit is how many products that aren't archived the account may have,
// or nil for no limit (an admin).
func WatchLimit(account store.Account) *int {
	if account.Admin() {
		return nil
	}
	n := accountWatchLimit
	return &n
}

// AccountRules keeps message drafts, which use the shared Marktplaats account,
// out of normal accounts' watches. Alerts go by the account's own Telegram chat,
// which SaveSettings and CreateFor check.
func AccountRules(cfg config.Config, account store.Account) error {
	if account.Admin() {
		return nil
	}
	if cfg.Messaging.Mode != "" && cfg.Messaging.Mode != "off" {
		return i18n.E("watch.drafts_unavailable")
	}
	return nil
}
