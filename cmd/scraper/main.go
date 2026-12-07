// Command marktplaats-scraper is the scraper service: it claims due watches
// and price checks from Postgres and searches Marktplaats for them. Run as
// many as you like, each with its own SCRAPER_ID.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/products"
	"marktplaats-monitor/internal/scam"
	"marktplaats-monitor/internal/scraper"
	"marktplaats-monitor/internal/secrets"
	"marktplaats-monitor/internal/store"
)

// warnAboutAppKey logs which app keys a scraper was handed: it never reads
// them (#137), and shouldn't get them. It returns the names it found.
func warnAboutAppKey(getenv func(string) string) []string {
	var found []string
	for _, name := range []string{secrets.EnvKey, secrets.EnvPreviousKey} {
		if getenv(name) != "" {
			found = append(found, name)
		}
	}
	if len(found) > 0 {
		slog.Warn("the scraper ignores "+strings.Join(found, " and ")+"; don't give app keys to scrapers (#137)", "set", found)
	}
	return found
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// scraperIDPattern keeps SCRAPER_ID short and readable in logs and on the
// dashboard.
var scraperIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

func run(args []string) error {
	command := "run"
	if len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		command = args[0]
		args = args[1:]
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	configPath := flags.String("config", "", "JSON settings file for search, instead of the watch's settings")
	watchID := flags.String("watch", "", "product watch ID for once (required) and search; see GET /api/watches")
	query := flags.String("query", "", "override the product search text (search)")
	limit := flags.Int("limit", 0, "override the search page size (search)")
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Commands: run (the default), once, search")
		fmt.Fprintln(flags.Output(), "  run     claim due watches and price checks until stopped")
		fmt.Fprintln(flags.Output(), "  once    check one watch now, when it is due, and print what it found")
		fmt.Fprintln(flags.Output(), "  search  run one search and print the listings, without saving anything")
		fmt.Fprintln(flags.Output(), "  healthcheck  exit 0 when run reached Postgres in the last 90 seconds")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected command arguments")
	}
	// once checks the watch with its saved settings; the overrides are for search.
	if command == "once" && (*configPath != "" || *query != "" || *limit != 0) {
		return errors.New("once uses the watch's saved settings; -config, -query and -limit are only for search")
	}
	switch command {
	case "run", "once", "search", "healthcheck":
	default:
		return errors.New("unknown command; run with -h for help")
	}
	scraperID := env("SCRAPER_ID", store.DefaultScraperID)
	if !scraperIDPattern.MatchString(scraperID) {
		return errors.New("SCRAPER_ID must be 1 to 40 lowercase letters, digits and dashes")
	}
	// The health check reads what run writes, without a database.
	aliveFile := filepath.Join(os.TempDir(), "marktplaats-scraper-"+scraperID+".alive")
	if command == "healthcheck" {
		return scraper.Alive(aliveFile, time.Now())
	}
	// The AI check opens the scrapers' copy of the API key with their own key,
	// and a scraper holds no other (#137): it parses pages sellers control. A
	// single search needs no secret.
	scraperKey, err := secrets.ScraperFromEnv()
	if err != nil && !errors.Is(err, secrets.ErrNoKey) && command != "search" {
		return err
	}
	if scraperKey == nil && command != "search" {
		return errors.New("set " + secrets.EnvScraperKey + " to 32 random bytes in base64 (openssl rand -base64 32); the scrapers open their copy of the AI key with it")
	}
	// The app key is never read here. A compose of its own that still hands it
	// over should stop doing so.
	warnAboutAppKey(os.Getenv)
	// Every Marktplaats request (search, listing and seller pages, photos) goes
	// through this scraper's proxy, when it has one; OpenAI's API does not.
	proxy, err := marktplaats.ParseProxy(os.Getenv("PROXY_URL"))
	if err != nil {
		return err
	}
	client := marktplaats.NewProxyClient(proxy)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	postgresURL, mongoURL := os.Getenv("DATABASE_URL"), os.Getenv("MONGO_URL")
	if postgresURL == "" || mongoURL == "" {
		return errors.New("set DATABASE_URL and MONGO_URL: the scraper takes its work from Postgres and stores listings in MongoDB")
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
	st, err := store.OpenStore(ctx, databases.Postgres, products.New(databases.Mongo), scraperID, nil)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	st.ScraperKey = scraperKey
	// Scrapers that search from the same address share a refusal or a wait.
	if err := st.SetEgress(ctx, marktplaats.ProxyLabel(proxy)); err != nil {
		return fmt.Errorf("register scraper address: %w", err)
	}
	if *watchID != "" {
		if command == "run" {
			return errors.New("run checks every watch; -watch is only for once and search")
		}
		active, err := st.WatchIsActive(ctx, *watchID)
		if err != nil || !monitor.UUIDPattern.MatchString(*watchID) || !active {
			return errors.Join(err, monitor.ErrWatchNotFound)
		}
		st = st.ForWatch(*watchID)
	}
	searcher := &marktplaats.Marktplaats{HTTP: client}
	if command == "search" {
		cfg, revision, err := st.LoadSettings(config.DefaultConfig())
		if err != nil {
			return err
		}
		if *configPath != "" || revision == 0 {
			path := *configPath
			if path == "" {
				path = env("APP_CONFIG", "config/config.json")
			}
			if cfg, err = config.LoadConfig(path); err != nil {
				return err
			}
		}
		if *query != "" {
			cfg.Search.Query = *query
		}
		if *limit != 0 {
			cfg.Search.Limit = *limit
		}
		if err = cfg.Validate(); err != nil {
			return err
		}
		slog.Warn("one-shot search using an unofficial website endpoint", "proxy", marktplaats.ProxyLabel(proxy))
		searched, err := scraper.SearchWithLogs(ctx, searcher, cfg.Search, slog.Default().With("watch_id", st.WatchID), st.WithoutSkippedSellers)
		if err != nil {
			return err
		}
		fmt.Print(string(config.PrettyJSON(searched.Products)))
		return nil
	}
	judge, err := scam.JudgeFromEnv(store.ScraperJudgeStore{Store: st}, os.Getenv)
	if err != nil {
		return err
	}
	s := &scraper.Scraper{
		Store: st.ForWatch(""), Searcher: searcher, Judge: judge, AliveFile: aliveFile,
		Inspector: &marktplaats.MarktplaatsInspector{HTTP: client},
	}
	if command == "once" {
		if st.WatchID == "" {
			return errors.New("once checks one watch: pass -watch with its ID")
		}
		result, err := s.CheckWatch(ctx, st.WatchID)
		if err != nil {
			return err
		}
		fmt.Print(string(config.PrettyJSON(result)))
		return nil
	}
	if err := judge.EndBudgetPause(ctx); err != nil {
		slog.Warn("AI budget pause", "error", err)
	}
	model, _ := judge.CurrentModel(ctx)
	slog.Info("scraper ready", "scraper_id", scraperID, "proxy", marktplaats.ProxyLabel(proxy), "ai_check", judge.Ready(ctx), "model", model)
	s.Run(ctx)
	return nil
}

func main() {
	// Human-readable terminal logs on stderr keep one-shot JSON stdout clean.
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err := run(os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		slog.Error("scraper", "error", err)
		os.Exit(1)
	}
}
