package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"marktplaats-monitor/internal/buyer/agent"
	"marktplaats-monitor/internal/buyer/llm"
	"marktplaats-monitor/internal/store"
)

// The buyer agent (#78) runs as its own process from the same image:
// `marktplaats-monitor buyer`, the compose service buyer.

const (
	buyerLease = 2 * time.Minute
	buyerIdle  = 15 * time.Second
)

// runBuyer takes one step after another while negotiations are due, until ctx
// ends. It runs only with BUYER_AGENT=on, so starting it by mistake does
// nothing.
func runBuyer(ctx context.Context, st *store.Store, getenv func(string) string) error {
	if getenv("BUYER_AGENT") != "on" {
		return errors.New("the buyer agent is off: set BUYER_AGENT=on to run it")
	}
	a, err := buyerAgent(st, getenv)
	if err != nil {
		return err
	}
	// A budget pause from yesterday, or from before a higher budget, ends when
	// there is room again.
	if ok, err := a.Model.Budget.Room(ctx, 1); err == nil && ok {
		if err := st.EndBuyerBudgetPause(ctx); err != nil {
			slog.Warn("buyer: budget pause not ended", "error", err)
		}
	}
	host, _ := os.Hostname()
	runner := agent.Runner{Store: st, Agent: a, Listings: llm.StoreListings{Store: st}, Worker: "buyer:" + host, Lease: buyerLease}
	slog.Info("buyer agent started", "model", a.Model.Model, "budget_usd", float64(a.Model.Budget.Daily)/1e6)
	buyerLoop(ctx, runner, buyerIdle)
	return nil
}

// stepper is agent.Runner, or a fake in tests.
type stepper interface {
	RunStep(ctx context.Context, now time.Time) (agent.Outcome, error)
}

// buyerLoop takes steps until ctx ends, resting idle when nothing is due or
// a step failed.
func buyerLoop(ctx context.Context, r stepper, idle time.Duration) {
	for ctx.Err() == nil {
		out, err := r.RunStep(ctx, time.Now())
		switch {
		case errors.Is(err, store.ErrNoNegotiation):
			sleep(ctx, idle)
			continue
		case err != nil:
			slog.Error("buyer: step failed", "error", err)
			sleep(ctx, idle)
			continue
		}
		u := out.Usage
		slog.Info("buyer: step", "negotiation", out.NegotiationID, "kind", out.Kind,
			"input_tokens", u.InputTokens, "output_tokens", u.OutputTokens, "cost_micro_usd", u.CostMicroUSD, "error", errText(out.Err))
	}
}

func buyerAgent(st *store.Store, getenv func(string) string) (*llm.Agent, error) {
	model, err := llm.FromEnv(st, getenv)
	if err != nil {
		return nil, err
	}
	model.Admit = func(ctx context.Context) error {
		until, _, _, err := st.BuyerPause(ctx)
		if err != nil {
			return err
		}
		if until.After(time.Now()) {
			return llm.ErrPaused
		}
		return nil
	}
	return &llm.Agent{Model: model, Store: st, Products: llm.DealProducts{Store: st}}, nil
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// buyerDryRun starts a dry-run negotiation on a listing of the watch st is
// for, for the watch's owner: the agent decides and sends nothing. The buyer
// service takes it; GET /api/negotiations/{id} shows what it would have sent.
func buyerDryRun(ctx context.Context, out io.Writer, st *store.Store, item string) error {
	if st.WatchID == "" {
		return errors.New("buyer-dry-run needs -watch with the product's ID")
	}
	w, err := st.Queries.GetWatch(ctx, st.WatchID)
	if err != nil || w.UserID == nil {
		return errors.Join(errors.New("no such product"), err)
	}
	owner := *w.UserID
	id, created, err := st.StartDryRun(ctx, owner, st.WatchID, item, 0, 0, time.Now())
	if errors.Is(err, store.ErrListingGone) {
		return fmt.Errorf("the product is archived or has no listing %s", item)
	}
	if errors.Is(err, store.ErrBuyerRulesOff) {
		return errors.New("the product's Koopregels are off: set them to Vraag mij of Automatisch first")
	}
	if err != nil {
		return err
	}
	if !created {
		fmt.Fprintf(out, "A negotiation on %s is open already: %s\n", item, id)
		return nil
	}
	fmt.Fprintf(out, "Dry run started: %s\nThe buyer service decides it and sends nothing; see GET /api/negotiations/%s.\n", id, id)
	return nil
}
