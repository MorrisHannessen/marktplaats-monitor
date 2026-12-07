// Package ai calls OpenAI's Responses API with an API key, inside a daily
// budget per purpose. It knows nothing about scams: the scam check (purpose
// "scam") builds its request on top of it, and the buyer agent (#78) will add
// a purpose of its own.
package ai

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // the budget's days are Dutch days on any server
)

// The purposes that spend from a budget of their own.
const (
	PurposeScam  = "scam"
	PurposeBuyer = "buyer"
)

const (
	DefaultBaseURL = "https://api.openai.com/v1"
	// DefaultPrices are gpt-6-luna's, checked on 2 November 2026.
	DefaultPrices = "gpt-6-luna=0.10/0.50"
	// EUSurcharge is what EU data residency (eu.api.openai.com) adds per token.
	EUSurcharge = 1.10
	// DefaultDailyBudgetUSD is a bit under €1. The budget is in dollars because
	// OpenAI bills in dollars, so there's no exchange rate to keep up.
	DefaultDailyBudgetUSD = "1.00"
)

// Price is what a model costs in dollars per million tokens.
type Price struct {
	InputPerM, OutputPerM float64
}

// MicroUSD is the cost of a number of tokens, in millionths of a dollar,
// rounded up. A dollar per million tokens is a millionth of a dollar per token.
func (p Price) MicroUSD(input, output int64) int64 {
	return int64(math.Ceil(float64(input)*p.InputPerM + float64(output)*p.OutputPerM))
}

// Config is the AI settings from the environment, the same in the web app and
// every scraper.
type Config struct {
	BaseURL string
	Prices  map[string]Price
	// ScamBudget is the scam check's daily budget in millionths of a dollar.
	ScamBudget int64
}

var priceModel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)

// ConfigFromEnv reads AI_BASE_URL, AI_PRICES and AI_DAILY_BUDGET_USD. An empty
// value is the default; anything else that isn't valid is an error, so a typo
// can never make every call free or the budget endless.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	value := func(key, fallback string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return fallback
	}
	var c Config
	var err error
	if c.BaseURL, err = ParseBaseURL(value("AI_BASE_URL", DefaultBaseURL)); err != nil {
		return c, err
	}
	if c.Prices, err = ParsePrices(value("AI_PRICES", DefaultPrices)); err != nil {
		return c, err
	}
	// EU data residency costs 10% more per token: the budget counts it.
	if u, _ := url.Parse(c.BaseURL); strings.HasPrefix(u.Hostname(), "eu.") {
		for model, p := range c.Prices {
			c.Prices[model] = Price{InputPerM: p.InputPerM * EUSurcharge, OutputPerM: p.OutputPerM * EUSurcharge}
		}
	}
	budget, err := positive("AI_DAILY_BUDGET_USD", value("AI_DAILY_BUDGET_USD", DefaultDailyBudgetUSD))
	if err != nil {
		return c, err
	}
	c.ScamBudget = int64(math.Floor(budget * 1e6))
	if c.ScamBudget <= 0 {
		return c, errors.New("AI_DAILY_BUDGET_USD is below a millionth of a dollar")
	}
	return c, nil
}

// maxDollars caps every setting in dollars, so a typo such as 5e13 can't
// overflow a cost into a negative number.
const maxDollars = 10_000

// BudgetFromEnv reads a daily budget in dollars from the variable name, with
// fallback when it is empty, as micro-USD. Anything invalid is an error.
func BudgetFromEnv(getenv func(string) string, name string, fallback float64) (int64, error) {
	text := strings.TrimSpace(getenv(name))
	if text == "" {
		text = strconv.FormatFloat(fallback, 'f', -1, 64)
	}
	v, err := positive(name, text)
	if err != nil {
		return 0, err
	}
	micro := int64(math.Floor(v * 1e6))
	if micro <= 0 {
		return 0, fmt.Errorf("%s is below a millionth of a dollar", name)
	}
	return micro, nil
}

func positive(name, text string) (float64, error) {
	v, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v > maxDollars {
		return 0, fmt.Errorf("%s must be a number above 0 and at most %d, in dollars, such as 1.00; got %q", name, maxDollars, text)
	}
	return v, nil
}

// ParsePrices reads "model=input/output;model=input/output", in dollars per
// million tokens.
func ParsePrices(text string) (map[string]Price, error) {
	out := map[string]Price{}
	for _, item := range strings.Split(text, ";") {
		if item = strings.TrimSpace(item); item == "" {
			continue
		}
		model, pair, ok := strings.Cut(item, "=")
		input, output, ok2 := strings.Cut(pair, "/")
		model = strings.TrimSpace(model)
		if !ok || !ok2 || !priceModel.MatchString(model) {
			return nil, fmt.Errorf("AI_PRICES: write each model as model=input/output in dollars per million tokens, such as gpt-6-luna=0.10/0.50; got %q", item)
		}
		in, err := positive("AI_PRICES input price of "+model, strings.TrimSpace(input))
		if err != nil {
			return nil, err
		}
		outPrice, err := positive("AI_PRICES output price of "+model, strings.TrimSpace(output))
		if err != nil {
			return nil, err
		}
		if _, twice := out[model]; twice {
			return nil, fmt.Errorf("AI_PRICES names %s twice", model)
		}
		out[model] = Price{in, outPrice}
	}
	if len(out) == 0 {
		return nil, errors.New("AI_PRICES names no model")
	}
	return out, nil
}

// ParseBaseURL accepts https, and http only on this machine (tests and a
// local fake), so a typo can't send the key unencrypted.
func ParseBaseURL(text string) (string, error) {
	u, err := url.Parse(text)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("AI_BASE_URL must be a URL such as %s; got %q", DefaultBaseURL, text)
	}
	host := u.Hostname()
	local := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if u.Scheme != "https" && (u.Scheme != "http" || !local) {
		return "", fmt.Errorf("AI_BASE_URL must use https (http only for localhost); got %q", text)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

var amsterdam = func() *time.Location {
	location, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		panic(err) // time/tzdata is embedded
	}
	return location
}()

// Day is the budget day of t: its date in Amsterdam, at midnight UTC so it
// travels as that date.
func Day(t time.Time) time.Time {
	y, m, d := t.In(amsterdam).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// MonthStart is the first budget day of t's month in Amsterdam.
func MonthStart(t time.Time) time.Time {
	y, m, _ := t.In(amsterdam).Date()
	return time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
}

// NextMidnight is when the budget day after t's starts.
func NextMidnight(t time.Time) time.Time {
	y, m, d := t.In(amsterdam).Date()
	return time.Date(y, m, d+1, 0, 0, 0, 0, amsterdam)
}

// DayEnd is when the budget day day (as Day returns it) ends.
func DayEnd(day time.Time) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day()+1, 0, 0, 0, 0, amsterdam)
}
