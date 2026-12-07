package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"marktplaats-monitor/internal/i18n"
)

// What can go wrong, for the caller to act on. The i18n errors also end up in
// app_state as notes, so the card shows them in the reader's language.
var (
	// ErrNoKey: no admin saved an API key yet.
	ErrNoKey = errors.New("no OpenAI API key saved")
	// ErrKeyUnreadable: the saved key doesn't open with this process's key: the
	// app key in the web app, the scrapers' key for their copy (#137).
	ErrKeyUnreadable = errors.New("the saved OpenAI API key doesn't open with this server's key")
	// ErrBadKey: OpenAI refused the key, or what it may use: a 401, or a 403 or
	// 404 on /responses (no Responses permission, or no access to the model).
	ErrBadKey = i18n.E("ai.bad_key")
	// ErrSpendLimit: OpenAI's own spend limit or the prepaid credit is used up.
	ErrSpendLimit = i18n.E("ai.spend_limit")
	// ErrRateLimited: too many requests for now (429 without a spend limit).
	ErrRateLimited = errors.New("OpenAI rate limit")
	// ErrKeyReplaced: OpenAI refused a key an admin replaced during the call.
	// It says nothing about the new key, so it pauses nothing.
	ErrKeyReplaced = errors.New("the OpenAI API key changed during the call")
)

// ErrNoPrice means AI_PRICES has no price for the model, so a call can't be
// counted against the budget and doesn't go out.
func ErrNoPrice(model string) error { return i18n.E("ai.no_price", model) }

// The 429 codes (or types) of OpenAI's spend limits and an empty balance.
var spendLimitCodes = map[string]bool{
	"project_spend_limit_exceeded": true, "organization_spend_limit_exceeded": true,
	"credit_balance_exhausted": true, "insufficient_quota": true,
}

// APIError is an answer from OpenAI other than 200. It keeps only the status,
// code and type: OpenAI's message can quote part of the key.
type APIError struct {
	Status     int
	Code, Type string
	kind       error
}

func (e *APIError) Error() string {
	detail := e.Code
	if detail == "" {
		detail = e.Type
	}
	if detail != "" {
		return fmt.Sprintf("OpenAI HTTP %d (%s)", e.Status, detail)
	}
	return fmt.Sprintf("OpenAI HTTP %d", e.Status)
}

func (e *APIError) Unwrap() error { return e.kind }

// errorCode is what an OpenAI error code or type looks like: lowercase words
// joined by underscores. A key never does: it has digits, capitals and dashes.
var errorCode = regexp.MustCompile(`^[a-z][a-z_.]{0,63}$`)

// safeWord keeps an error code only when it looks like one.
func safeWord(s string) string {
	if !errorCode.MatchString(s) {
		return ""
	}
	return s
}

func apiError(status int, body []byte) *APIError {
	var raw struct {
		Error struct {
			Code any    `json:"code"`
			Type string `json:"type"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &raw)
	code, _ := raw.Error.Code.(string)
	e := &APIError{Status: status, Code: safeWord(code), Type: safeWord(raw.Error.Type)}
	switch {
	case status == http.StatusUnauthorized:
		e.kind = ErrBadKey
	case status == http.StatusTooManyRequests && (spendLimitCodes[e.Code] || spendLimitCodes[e.Type]):
		e.kind = ErrSpendLimit
	case status == http.StatusTooManyRequests:
		e.kind = ErrRateLimited
	}
	return e
}

// notRun are the answers to a request OpenAI turned down before running it:
// nothing is billed. Any other answer but a 200 may have run, so it counts.
var notRun = map[int]bool{400: true, 401: true, 403: true, 404: true, 409: true, 413: true, 415: true, 422: true, 429: true}

// KeySource gives the API key for each call, so a new key reaches every
// process at once. It returns ErrNoKey or ErrKeyUnreadable when there is none.
type KeySource interface {
	AIKey(ctx context.Context) (string, error)
}

// Client calls OpenAI with the admin's key.
type Client struct {
	HTTP   *http.Client
	Base   string // AI_BASE_URL
	Keys   KeySource
	Prices map[string]Price
	// RetryWait is how long to wait before the one retry; tests shorten it.
	RetryWait time.Duration
}

func (c *Client) base() string {
	if c.Base == "" {
		return DefaultBaseURL
	}
	return c.Base
}

// httpClient never follows a redirect: it would carry the key to wherever it
// points, maybe over http, and repeat a POST under one reservation.
func (c *Client) httpClient() *http.Client {
	client := http.Client{}
	if c.HTTP != nil {
		client = *c.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client
}

// Price returns the model's price, or ErrNoPrice.
func (c *Client) Price(model string) (Price, error) {
	price, ok := c.Prices[model]
	if !ok {
		return Price{}, ErrNoPrice(model)
	}
	return price, nil
}

// Request is one call to POST /responses.
type Request struct {
	// Body is the request without model and max_output_tokens, which Run adds.
	Body            map[string]any
	Model           string
	MaxOutputTokens int64
	// InputTokens is the most the input can be (EstimateTokens); it only
	// decides how much is reserved.
	InputTokens int64
	// Admit runs before each attempt, also the retry, and stops it with its
	// error: the caller's pause, set by another scraper meanwhile.
	Admit func(context.Context) error
}

// photoTokens is the most one photo can count as input: at detail auto a
// model reads at most 1,536 patches, at up to 2.5 tokens each.
const photoTokens = 4000

// EstimateTokens is the most text and photos can count as input. A token is
// never less than one byte, so the text counts a token per byte, plus room for
// the framing OpenAI adds around each message and photo.
func EstimateTokens(text string, photos int) int64 {
	return int64(len(text)) + 500 + int64(photos)*photoTokens
}

// Tokens is what a call used. Output includes the reasoning tokens.
type Tokens struct {
	Input, Output int64
}

// Response is the part of a Responses API answer the callers read.
type Response struct {
	Model             string `json:"model"`
	Status            string `json:"status"`
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Output []struct {
		Type string `json:"type"`
		// Name, CallID and Arguments are a function_call's.
		Name      string `json:"name"`
		CallID    string `json:"call_id"`
		Arguments string `json:"arguments"`
		Content   []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"output"`
	Usage *struct {
		InputTokens  *int64 `json:"input_tokens"`
		OutputTokens *int64 `json:"output_tokens"`
	} `json:"usage"`
}

// tokens is the answer's usage, when it is complete and makes sense; an
// answer without it can't say what it cost.
func (r *Response) tokens(maxOutput int64) (Tokens, bool) {
	if r.Usage == nil || r.Usage.InputTokens == nil || r.Usage.OutputTokens == nil {
		return Tokens{}, false
	}
	in, out := *r.Usage.InputTokens, *r.Usage.OutputTokens
	if in < 0 || out < 0 || in > 2_000_000 || out > max(maxOutput, 0)+1000 {
		return Tokens{}, false
	}
	return Tokens{Input: in, Output: out}, true
}

// Text joins the answer's output text. refused is true when the model
// declined.
func (r *Response) Text() (text string, refused bool) {
	var b strings.Builder
	for _, item := range r.Output {
		if item.Type != "message" {
			continue
		}
		for _, part := range item.Content {
			switch part.Type {
			case "refusal":
				return "", true
			case "output_text":
				b.WriteString(part.Text)
			}
		}
	}
	return b.String(), false
}

// FunctionCall is one tool call in an answer; Arguments is its JSON.
type FunctionCall struct {
	Name, CallID, Arguments string
}

// FunctionCalls lists the answer's tool calls, in order.
func (r *Response) FunctionCalls() []FunctionCall {
	var out []FunctionCall
	for _, item := range r.Output {
		if item.Type == "function_call" {
			out = append(out, FunctionCall{Name: item.Name, CallID: item.CallID, Arguments: item.Arguments})
		}
	}
	return out
}

// MaxAttempts is how many times Run sends one request at most: once, and
// once more after a server error, a rate limit or a dropped connection. Each
// attempt can be billed.
const MaxAttempts = 2

// Cost is what Run counted against the budget, over every attempt: the
// settled usage of an answer, the whole reservation of an attempt whose
// outcome is unknown, nothing for one OpenAI turned down unrun.
type Cost struct {
	Calls, InputTokens, OutputTokens, MicroUSD int64
}

// Run sends req within budget; see RunCost.
func (c *Client) Run(ctx context.Context, budget *Budget, req Request) (*Response, error) {
	response, _, err := c.RunCost(ctx, budget, req)
	return response, err
}

// RunCost sends req within budget, and returns what it counted, also with an
// error. Each attempt reserves what it can cost at most
// first, and settles afterwards: the real cost for an answer, nothing for a
// request OpenAI refused, and the whole reservation when the outcome is
// unknown (a timeout, a dropped connection, a 5xx, an answer without usage),
// because OpenAI may have billed it. It retries once after a rate limit, a 5xx
// or a dropped connection; the key and Admit are checked again before it. A
// 200 comes back whatever its status; the caller checks it.
func (c *Client) RunCost(ctx context.Context, budget *Budget, req Request) (*Response, Cost, error) {
	var cost Cost
	price, err := c.Price(req.Model)
	if err != nil {
		return nil, cost, err
	}
	body := make(map[string]any, len(req.Body)+2)
	for k, v := range req.Body {
		body[k] = v
	}
	body["model"], body["max_output_tokens"] = req.Model, req.MaxOutputTokens
	data, err := json.Marshal(body)
	if err != nil {
		return nil, cost, err
	}
	most := price.MicroUSD(req.InputTokens, req.MaxOutputTokens)
	for attempt := 0; ; attempt++ {
		if req.Admit != nil {
			if err := req.Admit(ctx); err != nil {
				return nil, cost, err
			}
		}
		key, err := c.Keys.AIKey(ctx)
		if err != nil {
			return nil, cost, err
		}
		reservation, err := budget.Reserve(ctx, most)
		if err != nil {
			return nil, cost, err
		}
		response, err := c.post(ctx, key, data, req.MaxOutputTokens,
			func(used Tokens) error {
				cost.Calls++
				cost.InputTokens += used.Input
				cost.OutputTokens += used.Output
				cost.MicroUSD += price.MicroUSD(used.Input, used.Output)
				return budget.Settle(ctx, reservation, price, used)
			},
			func(billed bool) error {
				if billed {
					cost.Calls++
					cost.MicroUSD += reservation.Amount
					return budget.Charge(ctx, reservation)
				}
				return budget.Release(ctx, reservation)
			})
		if err == nil {
			return response, cost, nil
		}
		if errors.Is(err, ErrBadKey) {
			// A key replaced meanwhile isn't the one OpenAI refused.
			if now, keyErr := c.Keys.AIKey(ctx); keyErr == nil && now != key {
				return nil, cost, ErrKeyReplaced
			}
		}
		var apiErr *APIError
		retry := ctx.Err() == nil && attempt < MaxAttempts-1 &&
			(errors.As(err, &apiErr) && (apiErr.Status >= 500 || errors.Is(err, ErrRateLimited)) || errors.Is(err, errDropped))
		if !retry {
			return nil, cost, err
		}
		wait := c.RetryWait
		if wait == 0 {
			wait = 2 * time.Second
		}
		select {
		case <-ctx.Done():
			return nil, cost, ctx.Err()
		case <-time.After(wait):
		}
	}
}

var errDropped = errors.New("OpenAI request failed")

// post sends one attempt and ends its reservation through settle (an answer
// with usage) or end (billed: possibly; not billed: surely not).
func (c *Client) post(ctx context.Context, key string, data []byte, maxOutput int64, settle func(Tokens) error, end func(billed bool) error) (*Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base()+"/responses", bytes.NewReader(data))
	if err != nil {
		return nil, errors.Join(err, end(false))
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, errors.Join(ctx.Err(), end(true))
		}
		// The error names the URL, never the key; it says no more than this.
		return nil, errors.Join(errDropped, end(true))
	}
	defer resp.Body.Close()
	b, readErr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != http.StatusOK {
		e := apiError(resp.StatusCode, b)
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound {
			// On /responses: no Responses permission, or no access to the model.
			e.kind = ErrBadKey
		}
		return nil, errors.Join(e, end(!notRun[resp.StatusCode]))
	}
	var out Response
	if readErr != nil || json.Unmarshal(b, &out) != nil {
		return nil, errors.Join(errors.New("OpenAI answer was unreadable"), end(true))
	}
	used, ok := out.tokens(maxOutput)
	if !ok {
		return nil, errors.Join(errors.New("OpenAI answer had no usable usage"), end(true))
	}
	if err := settle(used); err != nil {
		// The answer is good. The reservation stays until midnight, which errs
		// on the safe side.
		slog.Warn("AI usage not settled", "error", err)
	}
	return &out, nil
}

// CheckKey asks OpenAI whether key may use model (GET /models/{model}). It
// returns nil, an *APIError (401 bad key, 403 missing permissions, 404 no
// access to the model) or another error when OpenAI can't be reached.
func (c *Client) CheckKey(ctx context.Context, key, model string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base()+"/models/"+url.PathEscape(model), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return errDropped
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return apiError(resp.StatusCode, b)
	}
	return nil
}
