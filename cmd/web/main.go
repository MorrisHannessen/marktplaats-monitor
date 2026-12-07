package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"marktplaats-monitor/internal/ai"
	"marktplaats-monitor/internal/buyer"
	buyersender "marktplaats-monitor/internal/buyer/sender"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/mail"
	"marktplaats-monitor/internal/marktplaats/session"
	"marktplaats-monitor/internal/metrics"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/outbox"
	"marktplaats-monitor/internal/products"
	"marktplaats-monitor/internal/scam"
	"marktplaats-monitor/internal/secrets"
	"marktplaats-monitor/internal/store"
	"marktplaats-monitor/internal/web"
)

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// migrate prepares the databases for this build and exits. Compose runs it as
// the one-shot migrate service, signed in as the migrate users, before it
// starts the app.
func migrate(ctx context.Context) error {
	postgresURL, mongoURL := os.Getenv("DATABASE_URL"), os.Getenv("MONGO_URL")
	if postgresURL == "" && mongoURL == "" {
		return errors.New("migrate needs DATABASE_URL, MONGO_URL or both")
	}
	retention, err := searchRetention()
	if err != nil {
		return err
	}
	databases, err := store.OpenDatabases(ctx, postgresURL, mongoURL, env("MONGO_DB", store.DefaultMongoDatabase))
	if err != nil {
		return err
	}
	defer func() {
		if err := databases.Close(); err != nil {
			slog.Warn("close databases", "error", err)
		}
	}()
	if err = store.MigrateDatabases(ctx, databases, retention); err != nil {
		return err
	}
	slog.Info("databases ready", "postgres", databases.Postgres != nil, "mongodb", databases.Mongo != nil, "search_retention_days", int(retention/(24*time.Hour)))
	return nil
}

// searchRetention reads SEARCH_RETENTION_DAYS: how long MongoDB keeps the
// record of each search.
func searchRetention() (time.Duration, error) {
	value := os.Getenv("SEARCH_RETENTION_DAYS")
	if value == "" {
		return products.DefaultSearchRetention, nil
	}
	days, err := strconv.Atoi(value)
	if err != nil || days < 1 || days > maxSearchRetentionDays {
		return 0, fmt.Errorf("SEARCH_RETENTION_DAYS must be a whole number of days from 1 to %d", maxSearchRetentionDays)
	}
	return time.Duration(days) * 24 * time.Hour, nil
}

// maxSearchRetentionDays is about ten years; MongoDB's TTL limit is 68 years.
const maxSearchRetentionDays = 3650

// count is "1 product" or "2 products".
func count(n int64, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}

// changeRole runs make-admin or remove-admin. Compose runs them through the
// migrate service, because only its database login may change a role, and they
// need Postgres only.
func changeRole(ctx context.Context, out io.Writer, command, email string) error {
	postgresURL := os.Getenv("DATABASE_URL")
	if postgresURL == "" {
		return errors.New(command + " needs DATABASE_URL, with the migrate login")
	}
	databases, err := store.OpenDatabases(ctx, postgresURL, "", "")
	if err != nil {
		return err
	}
	defer func() {
		if err := databases.Close(); err != nil {
			slog.Warn("close databases", "error", err)
		}
	}()
	if err = databases.CheckSchemas(ctx); err != nil {
		return err
	}
	if command == "make-admin" {
		made, err := store.MakeAdmin(ctx, databases.Postgres, email)
		if err != nil {
			return err
		}
		if made.AlreadyAdmin {
			fmt.Fprintf(out, "%s is already an admin.\n", made.Email)
		} else {
			// With the zone: a container runs in UTC, and this is how you check
			// that the account is yours.
			fmt.Fprintf(out, "%s (signed up %s) is now an admin.\n", made.Email, made.SignedUp.Local().Format("2 January 2006 15:04 MST"))
		}
		if made.Products > 0 || made.PriceChecks > 0 {
			fmt.Fprintf(out, "Moved from the old owner login: %s, %s.\n", count(made.Products, "product"), count(made.PriceChecks, "price check"))
		}
		if made.TelegramUnlinked {
			fmt.Fprintln(out, "Its Telegram chat was unlinked, and the chat isn't told: link it again on the dashboard.")
		}
		if !made.AlreadyAdmin || made.Products > 0 || made.PriceChecks > 0 {
			slog.Info("role changed", "email", made.Email, "role", store.RoleAdmin, "moved_products", made.Products, "moved_price_checks", made.PriceChecks)
		}
		return nil
	}
	removed, err := store.RemoveAdmin(ctx, databases.Postgres, email)
	if err != nil {
		return err
	}
	if removed.NotAdmin {
		fmt.Fprintf(out, "%s is not an admin; nothing changed.\n", removed.Email)
		return nil
	}
	fmt.Fprintf(out, "%s is now a normal user. They keep %s, but can't add or restore one while they're at the limit.\n", removed.Email, count(removed.Products, "product"))
	if removed.DraftsOff > 0 {
		fmt.Fprintf(out, "Turned off message drafts on %s, and cancelled the open ones.\n", count(removed.DraftsOff, "product"))
	}
	if removed.SessionDisconnected {
		fmt.Fprintln(out, "Disconnected their Marktplaats session, and stopped their negotiations.")
	}
	slog.Info("role changed", "email", removed.Email, "role", store.RoleUser, "drafts_off", removed.DraftsOff, "session_disconnected", removed.SessionDisconnected)
	return nil
}

// buyerSendEnabled reads BUYER_SEND_ENABLED: unset or false is off.
func buyerSendEnabled() (bool, error) {
	v := strings.TrimSpace(os.Getenv("BUYER_SEND_ENABLED"))
	if v == "" {
		return false, nil
	}
	on, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("BUYER_SEND_ENABLED must be true or false, not %q", v)
	}
	return on, nil
}

// resetPassword runs reset-password: a link to choose a new password, for any
// account, admins included, which the form never sends. It prints the link
// instead of emailing it, so it also helps someone who lost their mailbox. The
// new password is typed in the browser, never in a terminal. Compose runs it
// through the migrate service, like make-admin, with the app's MAIL_ENABLED,
// so it can say whether the web app emails the change.
func resetPassword(ctx context.Context, out io.Writer, email string, reopen bool, now time.Time) error {
	postgresURL := os.Getenv("DATABASE_URL")
	if postgresURL == "" {
		return errors.New("reset-password needs DATABASE_URL")
	}
	site, err := web.SiteFromEnv()
	if err != nil {
		return err
	}
	mailOn, err := mail.EnabledFromEnv()
	if err != nil {
		return err
	}
	if site == "" {
		return errors.New("reset-password needs APP_URL, the site's address, for the link")
	}
	databases, err := store.OpenDatabases(ctx, postgresURL, "", "")
	if err != nil {
		return err
	}
	defer func() {
		if err := databases.Close(); err != nil {
			slog.Warn("close databases", "error", err)
		}
	}()
	if err = databases.CheckSchemas(ctx); err != nil {
		return err
	}
	token, account, reopened, err := store.ServerReset(ctx, databases.Postgres, email, reopen, now)
	if err != nil {
		return err
	}
	if reopen && reopened {
		fmt.Fprintf(out, "The account is deleted: it can be restored for %d days from now. Signing in with the new password offers Account herstellen.\n", int(store.RestoreWindow.Hours()/24))
	} else if reopen {
		fmt.Fprintln(out, "The account isn't deleted: -restore changed nothing.")
	}
	fmt.Fprintf(out, "Reset link for %s (%s). It works for one hour, once:\n%s\n", account.Email, account.Role, mail.ResetLink(site, account.Language, token))
	if mailOn {
		fmt.Fprintln(out, "Open it in your browser. Nothing was emailed; choosing the new password signs the account out everywhere and emails it that the password changed.")
	} else {
		fmt.Fprintln(out, "Open it in your browser. Nothing was emailed; choosing the new password signs the account out everywhere. Email is off (MAIL_ENABLED=false), so nobody is emailed that the password changed.")
	}
	// The account, not the link: whoever reads the log mustn't be able to use it.
	slog.Info("reset link made on the server", "user_id", account.ID)
	return nil
}

// sellerData runs prune-listings or forget-seller. They delete from MongoDB,
// which only the migrate login may, so Compose runs them through the migrate
// service, like make-admin.
func sellerData(ctx context.Context, out io.Writer, command string, args []string, yes bool) error {
	postgresURL, mongoURL := os.Getenv("DATABASE_URL"), os.Getenv("MONGO_URL")
	if postgresURL == "" || mongoURL == "" {
		return errors.New(command + " needs DATABASE_URL and MONGO_URL, with the migrate logins")
	}
	databases, err := store.OpenDatabases(ctx, postgresURL, mongoURL, env("MONGO_DB", store.DefaultMongoDatabase))
	if err != nil {
		return err
	}
	defer func() {
		if err := databases.Close(); err != nil {
			slog.Warn("close databases", "error", err)
		}
	}()
	if err = databases.CheckSchemas(ctx); err != nil {
		return err
	}
	st, err := store.OpenStore(ctx, databases.Postgres, products.New(databases.Mongo), "", nil)
	if err != nil {
		return err
	}
	return runSellerData(ctx, out, st, command, args, yes, time.Now())
}

// runSellerData is sellerData once the databases are open. forget-seller
// only says what it would delete unless yes is set.
func runSellerData(ctx context.Context, out io.Writer, st *store.Store, command string, args []string, yes bool, now time.Time) error {
	if command == "prune-listings" {
		pruned, err := st.PruneListings(ctx, now)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Deleted %s and %s not seen for %d days, %s and %s in Postgres, and %s older than a day. Kept %s saved as a deal and seen in the last %d days.\n",
			count(pruned.Listings, "listing"), count(pruned.Sellers, "seller"), int(store.ListingRetention/(24*time.Hour)),
			count(pruned.WatchListings, "watch row"), count(pruned.Checks, "check"), count(pruned.SearchJobs, "price check"),
			count(int64(pruned.Kept), "listing"), int(store.SavedDealRetention/(24*time.Hour)))
		fmt.Fprintf(out, "Negotiations: stopped %s idle for %d days (%d after money moved), noted %s idle, cleared the texts of %s that ended %d days ago, deleted %s that ended %d days ago.\n",
			count(pruned.Negotiations.Stopped, "negotiation"), int(store.NegotiationIdle/(24*time.Hour)), int(store.NegotiationIdleLong/(24*time.Hour)),
			count(pruned.Negotiations.Noticed, "negotiation"),
			count(pruned.Negotiations.Cleared, "negotiation"), int(store.NegotiationTextRetention/(24*time.Hour)),
			count(pruned.Negotiations.Deleted, "negotiation"), int(store.NegotiationRetention/(24*time.Hour)))
		slog.Info("listings pruned", "listings", pruned.Listings, "sellers", pruned.Sellers, "watch_listings", pruned.WatchListings, "checks", pruned.Checks, "search_jobs", pruned.SearchJobs, "kept", pruned.Kept,
			"negotiations_stopped", pruned.Negotiations.Stopped, "negotiations_noticed", pruned.Negotiations.Noticed, "negotiations_cleared", pruned.Negotiations.Cleared, "negotiations_deleted", pruned.Negotiations.Deleted)
		return nil
	}
	seller, err := st.ResolveSeller(ctx, args[0])
	if err != nil {
		return err
	}
	forgot, err := st.ForgetSeller(ctx, seller, now, !yes)
	if err != nil {
		return err
	}
	who := fmt.Sprintf("Seller %d", seller)
	if forgot.Name != "" {
		who += fmt.Sprintf(" (stored as %q)", forgot.Name)
	}
	profile := "We have no profile of theirs."
	if forgot.Mongo.Seller {
		profile = "Their profile is deleted too."
	}
	what := fmt.Sprintf("%s from MongoDB, %s, %s and %s in Postgres, %s that showed them, and take them out of %s and %s. %s",
		count(forgot.Mongo.Listings, "listing"), count(forgot.WatchListings, "watch row"), count(forgot.Checks, "check"), count(forgot.Negotiations, "negotiation"),
		count(forgot.SearchJobs, "price check"), count(forgot.Mongo.Searches, "search log"), count(forgot.PhotoMatches, "photo check"), profile)
	if !yes {
		fmt.Fprintf(out, "Dry run, nothing changed. %s: this would delete %s\n", who, what)
		if forgot.Name == "" {
			fmt.Fprintln(out, "We have no name for this seller ID, so check it against the profile link they sent before going on.")
		}
		if forgot.AlreadySkipped {
			fmt.Fprintln(out, "They are on the skip list already.")
		}
		fmt.Fprintln(out, "Check that the person asking is this seller (docs/OPERATIONS.md, Sellers' data), then run it again with -yes.")
		return nil
	}
	fmt.Fprintf(out, "%s is forgotten: deleted %s Their listings are skipped from now on.\n", who, strings.Replace(what, "and take them out of", "and took them out of", 1))
	// No name in the log: the log is kept, the objection asks us to forget.
	slog.Info("seller forgotten", "seller_id", seller, "listings", forgot.Mongo.Listings, "watch_listings", forgot.WatchListings, "search_jobs", forgot.SearchJobs, "negotiations", forgot.Negotiations)
	return nil
}

// reseal seals every stored secret with the current app key, after a change of
// keys. It needs Postgres only.
func reseal(ctx context.Context, out io.Writer) error {
	keys, err := secrets.FromEnv()
	if err != nil {
		return err
	}
	postgresURL := os.Getenv("DATABASE_URL")
	if postgresURL == "" {
		return errors.New("reseal needs DATABASE_URL")
	}
	databases, err := store.OpenDatabases(ctx, postgresURL, "", "")
	if err != nil {
		return err
	}
	defer func() {
		if err := databases.Close(); err != nil {
			slog.Warn("close databases", "error", err)
		}
	}()
	if err = databases.CheckSchemas(ctx); err != nil {
		return err
	}
	st, err := store.OpenStore(ctx, databases.Postgres, nil, "", keys)
	if err != nil {
		return err
	}
	results, err := st.Reseal(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Current key %s. Sealed again with it:\n", keys.CurrentID())
	unreadable := false
	for _, r := range results {
		what := "none stored"
		switch r.State {
		case store.ResealCurrent:
			what = "already current"
		case store.ResealDone:
			what = "was " + r.Was
		case store.ResealUnreadable:
			unreadable = true
			what = "can't be opened, left as it is"
			if r.Was != "" {
				what = "can't be opened (sealed with " + r.Was + "), left as it is"
			}
		}
		fmt.Fprintf(out, "  %-32s %s\n", r.Place, what)
	}
	switch previous := keys.PreviousID(); {
	case unreadable:
		fmt.Fprintf(out, "Paste what can't be opened again under Profile → Connections, or set its key in %s and run reseal again.\n", secrets.EnvPreviousKey)
	case previous != "":
		fmt.Fprintf(out, "Nothing stored uses %s any more. Remove %s and run docker compose up -d.\n", previous, secrets.EnvPreviousKey)
	}
	return nil
}

func run(args []string) error {
	command := "serve"
	if len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		command = args[0]
		args = args[1:]
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	configPath := flags.String("config", env("APP_CONFIG", "config/config.json"), "JSON settings file")
	address := flags.String("addr", env("APP_ADDR", "127.0.0.1:8080"), "local HTTP listen address")
	restore := flags.Bool("restore", false, "reset-password: also let a deleted account be restored for 30 days from now (#113)")
	yes := flags.Bool("yes", false, "forget-seller: really delete; without it, it only says what it would delete")
	watchID := flags.String("watch", "", "product watch ID for status and config (required for config, unless -config is set); see GET /api/watches")
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Commands: serve, status, config, resume, migrate, make-admin <email>, remove-admin <email>, reset-password [-restore] <email>, reseal, prune-listings, forget-seller [-yes] <seller ID or link>, scam-test, buyer, buyer-dry-run -watch <ID> <listing>, healthcheck")
		fmt.Fprintln(flags.Output(), "The scraper (marktplaats-scraper) runs the searches; see its -h for search and once.")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if command == "make-admin" || command == "remove-admin" {
		if flags.NArg() != 1 {
			return errors.New(command + " needs one email address")
		}
		return changeRole(ctx, os.Stdout, command, flags.Arg(0))
	}
	if command == "reset-password" {
		if flags.NArg() != 1 {
			return errors.New("reset-password needs one email address")
		}
		return resetPassword(ctx, os.Stdout, flags.Arg(0), *restore, time.Now())
	}
	if command == "forget-seller" || command == "prune-listings" {
		forgetArgs := flags.Args()
		// -yes may come after the link too.
		if command == "forget-seller" && len(forgetArgs) == 2 && (forgetArgs[1] == "-yes" || forgetArgs[1] == "--yes") {
			*yes, forgetArgs = true, forgetArgs[:1]
		}
		if command == "forget-seller" && len(forgetArgs) != 1 {
			return errors.New("forget-seller needs one seller ID, profile link or listing link")
		}
		if command == "prune-listings" && flags.NArg() != 0 {
			return errors.New("prune-listings takes no arguments")
		}
		return sellerData(ctx, os.Stdout, command, forgetArgs, *yes)
	}
	if flags.NArg() != 0 && command != "buyer-dry-run" {
		return errors.New("unexpected command arguments")
	}
	if command == "healthcheck" {
		_, port, err := net.SplitHostPort(*address)
		if err != nil {
			return errors.New("invalid listen address")
		}
		client := &http.Client{Timeout: 3 * time.Second}
		response, err := client.Get("http://127.0.0.1:" + port + "/healthz")
		if err != nil {
			return errors.New("healthcheck failed")
		}
		defer response.Body.Close()
		if response.StatusCode != 200 {
			return errors.New("healthcheck failed")
		}
		return nil
	}
	if command == "migrate" {
		return migrate(ctx)
	}
	if command == "reseal" {
		return reseal(ctx, os.Stdout)
	}
	// Refuse before anything else: this would store plain text again, or fail at the
	// first alert. status, config and resume touch no secret.
	keys, err := secrets.FromEnv()
	if err != nil && (command == "serve" || command == "scam-test") {
		return err
	}
	// The scrapers' key seals their copy of the OpenAI key (#137). The same key
	// as the app's would let a scraper open everything again.
	scraperKey, err := secrets.ScraperFromEnv()
	if err != nil && command == "serve" {
		if errors.Is(err, secrets.ErrNoKey) {
			return errors.New("set " + secrets.EnvScraperKey + " to 32 random bytes in base64 (openssl rand -base64 32), not the app key; the scrapers open their copy of the AI key with it")
		}
		return err
	}
	if scraperKey.Shares(keys) {
		return errors.New(secrets.EnvScraperKey + " must differ from " + secrets.EnvKey + " and " + secrets.EnvPreviousKey + ": the scrapers must not hold the app key")
	}
	postgresURL, mongoURL := os.Getenv("DATABASE_URL"), os.Getenv("MONGO_URL")
	if postgresURL == "" || mongoURL == "" {
		return errors.New("set DATABASE_URL and MONGO_URL: the app keeps its data in Postgres and MongoDB")
	}
	databases, err := store.OpenDatabases(ctx, postgresURL, mongoURL, env("MONGO_DB", store.DefaultMongoDatabase))
	if err != nil {
		return err
	}
	defer func() {
		if err := databases.Close(); err != nil {
			slog.Warn("close databases", "error", err)
		}
	}()
	if err = databases.CheckSchemas(ctx); err != nil {
		return err
	}
	// The web app is no scraper: it never calls marktplaats.nl.
	store, err := store.OpenStore(ctx, databases.Postgres, products.New(databases.Mongo), "", keys)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	store.ScraperKey = scraperKey
	// Assessed deal lists are kept a few seconds (#111).
	store.CacheDeals()
	if command == "serve" {
		// The scrapers' copy follows the key: after a new scraper key, or a
		// rollback that saved a key without its copy.
		wrote, err := store.SyncScraperAIKey(ctx)
		if err != nil {
			return fmt.Errorf("write the scrapers' copy of the AI key: %w", err)
		}
		if wrote {
			slog.Info("wrote the scrapers' copy of the AI key")
		}
	}
	// The AI buyer's Marktplaats session (#74): off unless
	// MARKTPLAATS_SESSION_LIVE=true. Off, none is connected or used.
	if store.SessionLive, err = session.LiveFromEnv(os.Getenv); err != nil {
		return err
	}
	if *watchID != "" {
		if command == "serve" {
			return errors.New("serve runs all watches; -watch is only for one-shot commands")
		}
		active, err := store.WatchIsActive(ctx, *watchID)
		if err != nil || !web.UUIDPattern.MatchString(*watchID) {
			return errors.Join(err, monitor.ErrWatchNotFound)
		}
		if !active {
			return monitor.ErrWatchNotFound
		}
		store = store.ForWatch(*watchID)
	}
	switch command {
	case "config":
		explicitConfig := false
		flags.Visit(func(f *flag.Flag) {
			if f.Name == "config" {
				explicitConfig = true
			}
		})
		if !explicitConfig && *watchID == "" {
			return errors.New("config shows the settings of one product: pass -watch with its ID, or -config to check a file")
		}
		cfg, _, err := store.LoadSettings(config.DefaultConfig())
		if err != nil {
			return err
		}
		if explicitConfig {
			cfg, err = config.LoadConfig(*configPath)
			if err != nil {
				return err
			}
		}
		if err = cfg.Validate(); err != nil {
			return err
		}
		fmt.Print(string(config.PrettyJSON(cfg)))
		return nil
	case "scam-test":
		// This command has no account, so no chat: it only prints the result. The
		// AI card (Profile → Connections) sends it to the admin's own chat.
		judge, err := scam.JudgeFromEnv(store, os.Getenv)
		if err != nil {
			return err
		}
		fmt.Println(monitor.ScamTestAlert(ctx, judge, i18n.Default))
		return nil
	case "buyer":
		return runBuyer(ctx, store, os.Getenv)
	case "buyer-dry-run":
		if flags.NArg() != 1 {
			return errors.New("buyer-dry-run needs -watch <product ID> and one listing ID, such as m2112345678")
		}
		return buyerDryRun(ctx, os.Stdout, store, flags.Arg(0))
	case "serve", "status", "resume":
	default:
		return errors.New("unknown command; run with -h for help")
	}
	if command == "status" {
		status, err := store.Status()
		if err != nil {
			return err
		}
		fmt.Print(string(config.PrettyJSON(status)))
		return nil
	}
	if command == "resume" {
		if err = store.Resume(); err != nil {
			return err
		}
		fmt.Println("Cleared the stored stop reason. Existing cooldown remains in force; no request was sent.")
		return nil
	}
	if err := web.CheckEnv(); err != nil {
		return err
	}
	if os.Getenv("APP_HOSTS") != "" && os.Getenv("APP_TRUSTED_PROXIES") == "" {
		slog.Warn("APP_HOSTS is set but APP_TRUSTED_PROXIES is not: behind a reverse proxy every client counts as the proxy's address for the sign-in limits, and cookies are not marked Secure")
	}
	if os.Getenv("APP_USERNAME") != "" || os.Getenv("APP_PASSWORD") != "" {
		slog.Warn("APP_USERNAME and APP_PASSWORD no longer do anything: sign up with your email, run make-admin, then remove them from .env")
	}
	if keys.PreviousID() != "" {
		slog.Warn(secrets.EnvPreviousKey + " is set: run reseal, then remove it and run docker compose up -d")
	}
	mailOn, err := mail.EnabledFromEnv()
	if err != nil {
		return err
	}
	var mailConfig, fallbackConfig *mail.Config
	if mailOn {
		if mailConfig, err = mail.ConfigFromEnv(); err != nil {
			return err
		}
		if fallbackConfig, err = mail.FallbackConfigFromEnv(); err != nil {
			return err
		}
		if mailConfig == nil {
			slog.Warn("SMTP_HOST is not set: emails such as password reset links wait in the outbox and expire there, unsent")
		}
	} else {
		// The SMTP settings aren't read at all, so a half-filled one doesn't stop the app.
		slog.Warn("MAIL_ENABLED=false: email is off. Sign-up makes the account at once without a code; the reset form, the email change and the admin's reset link are refused; no email is queued or sent, and the SMTP settings are ignored")
	}
	store.MailOff = !mailOn
	if store.MailBudget, err = mailBudgetFromEnv(); err != nil {
		return err
	}
	if mailOn && store.MailBudget.Off() {
		slog.Warn("MAIL_BUDGET_HOUR and MAIL_BUDGET_DAY are 0: nothing limits how many emails the app sends in total")
	}
	if mailOn && strings.TrimSpace(os.Getenv("CONTACT_EMAIL")) == "" {
		slog.Warn("CONTACT_EMAIL is not set: the question form on the homepage answers that email is off, and sends nothing")
	}
	if os.Getenv("APP_URL") == "" {
		slog.Warn("APP_URL is not set: the password reset form and the email change send no links, the other emails' links don't work, and Telegram messages carry none")
	}
	if err = store.CheckStoredSecrets(ctx); err != nil {
		return err
	}
	manager, err := monitor.NewManager(store)
	if err != nil {
		return err
	}
	judge, err := scam.JudgeFromEnv(store, os.Getenv)
	if err != nil {
		return err
	}
	manager.Judge = judge
	// A raised AI_DAILY_BUDGET_USD ends a pause for the budget at once.
	if err := judge.EndBudgetPause(ctx); err != nil {
		slog.Warn("AI budget pause", "error", err)
	}
	model, _ := judge.CurrentModel(ctx)
	slog.Info("scam checks", "ai_check", judge.Ready(ctx), "model", model, "daily_budget_usd", float64(judge.Budget.Daily)/1e6)
	server := &http.Server{Addr: *address, Handler: web.AppHandler(manager), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 35 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	listener, err := net.Listen("tcp", *address)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	// The scrapers queue alerts; the web app sends them, and reads what people send
	// the bot. Both send through one bot, so they share its limits.
	pacer := &monitor.Pacer{}
	sender := &monitor.Sender{Store: store, Pacer: pacer}
	updates := &monitor.TelegramUpdates{Store: store, Pacer: pacer, Site: strings.TrimRight(os.Getenv("APP_URL"), "/")}
	// The outbox: requests queue emails, and one web copy sends them. Without
	// a client (no SMTP_HOST, or email off) it sends nothing and only clears
	// out what expired: old emails, links and sign-ups.
	emails := &outbox.Sender{Store: store}
	if mailConfig != nil {
		emails.Mail = mail.NewClient(*mailConfig)
	}
	if fallbackConfig != nil {
		emails.Fallback = mail.NewClient(*fallbackConfig)
	}
	if mailOn {
		slog.Info("email providers", "first", hostOf(mailConfig), "fallback", hostOf(fallbackConfig))
	}
	buyerSend, err := buyerSendEnabled()
	if err != nil {
		return err
	}
	// Until the sender runs, a negotiation that starts is a dry run (#83). Set
	// before any worker reads the store.
	store.DryRunStarts = !buyerSend
	var workers sync.WaitGroup
	workers.Go(func() { sender.Run(ctx) })
	workers.Go(func() { updates.Run(ctx) })
	workers.Go(func() { emails.Run(ctx) })
	// Alerts by email (#33), for the accounts that turned them on: queued in
	// the outbox, like every other email.
	alertMail := &monitor.AlertMailer{Store: store, Site: strings.TrimRight(os.Getenv("APP_URL"), "/")}
	workers.Go(func() { alertMail.Run(ctx) })
	// The AI buyer's actions on Marktplaats and its inbox (#75), off unless
	// BUYER_SEND_ENABLED=true. Until #74 connects sessions no account has one:
	// an action finds none, the account's session becomes needs_login and
	// nothing is sent.
	if buyerSend {
		config, readGap, err := buyersender.FromEnv(os.Getenv)
		if err != nil {
			return err
		}
		// One pacer: the sender's and the reader's requests of an account together.
		markets := buyersender.Markets(buyersender.NoSessions{}, &buyersender.Pacer{Gap: readGap})
		buyerSender := &buyersender.Sender{Store: store, Markets: markets, Config: config}
		reader := &buyersender.Reader{Store: store, Markets: markets}
		buyersender.ReaderDefaults(reader)
		workers.Go(func() { buyerSender.Run(ctx) })
		workers.Go(func() { reader.Run(ctx) })
		slog.Info("the AI buyer's sender and inbox reader run (BUYER_SEND_ENABLED)")
	}
	// /metrics for the monitoring (#28), on a listener of its own that Caddy
	// never serves. Off without METRICS_ADDR.
	var metricsServer *http.Server
	if metricsAddress := os.Getenv("METRICS_ADDR"); metricsAddress != "" {
		// A typo stops the start; only a name that doesn't resolve yet waits.
		if _, port, err := net.SplitHostPort(metricsAddress); err != nil || port == "" {
			return fmt.Errorf("METRICS_ADDR %q: want host:port", metricsAddress)
		}
		buyerBudget, err := ai.BudgetFromEnv(os.Getenv, "AI_BUYER_DAILY_BUDGET_USD", buyer.DefaultDailyBudgetUSD)
		if err != nil {
			return err
		}
		metricsServer = &http.Server{Handler: metrics.Handler(store, judge.Budget.Daily, buyerBudget), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
		go serveMetrics(ctx, metricsServer, metricsAddress)
	}
	serverError := make(chan error, 1)
	go func() { serverError <- server.Serve(listener) }()
	slog.Info("web app ready", "address", *address, "postgres", databases.Postgres != nil, "mongodb", databases.Mongo != nil)
	select {
	case <-ctx.Done():
	case err = <-serverError:
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		cancel()
	}
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	_ = server.Shutdown(shutdownCtx)
	if metricsServer != nil {
		_ = metricsServer.Shutdown(shutdownCtx)
	}
	cancel()
	workers.Wait()
	return err
}

func main() {
	// Human-readable terminal logs on stderr keep one-shot JSON stdout clean.
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err := run(os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		slog.Error("monitor", "error", err)
		os.Exit(1)
	}
}

// hostOf is a provider's SMTP host for the startup log, "" for none.
func hostOf(c *mail.Config) string {
	if c == nil {
		return ""
	}
	return c.Host
}

// mailBudgetFromEnv reads the total email budget (#106): MAIL_BUDGET_HOUR and
// MAIL_BUDGET_DAY, 40 and 90 when unset, below the providers' quotas
// (docs/OPERATIONS.md). Both 0 switch it off.
func mailBudgetFromEnv() (store.MailBudget, error) {
	read := func(name string, fallback int) (int, error) {
		value := strings.TrimSpace(os.Getenv(name))
		if value == "" {
			return fallback, nil
		}
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 || n > store.MaxMailBudget {
			return 0, fmt.Errorf("%s must be a whole number of emails from 0 to %d, not %q", name, store.MaxMailBudget, value)
		}
		return n, nil
	}
	hour, err := read("MAIL_BUDGET_HOUR", 40)
	if err != nil {
		return store.MailBudget{}, err
	}
	day, err := read("MAIL_BUDGET_DAY", 90)
	if err != nil {
		return store.MailBudget{}, err
	}
	budget := store.MailBudget{Hour: hour, Day: day}
	if budget.Off() {
		return budget, nil
	}
	if hour == 0 || day == 0 {
		return store.MailBudget{}, errors.New("set MAIL_BUDGET_HOUR and MAIL_BUDGET_DAY both above 0, or both to 0 for no budget")
	}
	if hour < store.MinMailBudget {
		return store.MailBudget{}, fmt.Errorf("MAIL_BUDGET_HOUR must be %d or more, or 0 with the day for no budget: below it sign-ups get no email at all", store.MinMailBudget)
	}
	if day < hour {
		return store.MailBudget{}, fmt.Errorf("MAIL_BUDGET_DAY (%d) can't be below MAIL_BUDGET_HOUR (%d)", day, hour)
	}
	return budget, nil
}
