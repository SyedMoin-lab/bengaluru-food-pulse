package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/jackc/pgx/v5/pgxpool"

	"bengaluru-food-pulse/api/internal/config"
)

// Claude calls the Messages API with structured outputs. Every call is
// reserved in the ledger first and settled from the reported usage. The SDK
// never retries (WithMaxRetries(0)): River retries ordinary failures, and
// spend-limit errors are never retried.
type Claude struct {
	client anthropic.Client
	model  string
	cfg    config.Config
	ledger *Ledger
	log    *slog.Logger
}

// NewClaude builds the Claude client; ErrNotConfigured without
// ANTHROPIC_API_KEY or a model.
func NewClaude(cfg config.Config, pool *pgxpool.Pool, log *slog.Logger) (JSONCompleter, error) {
	c, err := NewClaudeClient(cfg, pool, log)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// NewClaudeClient is NewClaude returning the concrete type; extra request
// options (tests: option.WithBaseURL of an httptest server) are appended.
func NewClaudeClient(cfg config.Config, pool *pgxpool.Pool, log *slog.Logger, opts ...option.RequestOption) (*Claude, error) {
	key := strings.TrimSpace(cfg.Env.AnthropicAPIKey)
	model := strings.TrimSpace(cfg.LLM.ClaudeModel)
	if key == "" || model == "" {
		return nil, fmt.Errorf("%w: ANTHROPIC_API_KEY and llm.claude_model are required", ErrNotConfigured)
	}
	if pool == nil {
		return nil, errors.New("claude: a database pool is required for the spend ledger")
	}
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	timeout := cfg.LLM.ClaudeTimeout.Duration
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	all := append([]option.RequestOption{
		option.WithAPIKey(key),
		option.WithMaxRetries(0),
		option.WithRequestTimeout(timeout),
	}, opts...)
	return &Claude{
		client: anthropic.NewClient(all...),
		model:  model,
		cfg:    cfg,
		ledger: NewLedger(cfg, pool),
		log:    log.With("component", "llm.claude"),
	}, nil
}

func (c *Claude) Provider() string { return ProviderClaude }
func (c *Claude) Model() string    { return c.model }

// Ledger exposes the client's ledger (batch submission reserves with it).
func (c *Claude) Ledger() *Ledger { return c.ledger }

// SDK returns the underlying SDK client (Batch API).
func (c *Claude) SDK() *anthropic.Client { return &c.client }

// BuildParams builds the Messages request for req and returns the number
// of payload bytes (system + user) used for the token estimate:
//   - system: req.System as one text block with cache_control (5m) on it,
//     so the long stable prompt is the cached prefix;
//   - one user message: {"input": ..., "untrusted_content": ...};
//   - thinking disabled and output_config {effort low, format json_schema};
//   - no tools, no temperature/top_p/top_k.
func (c *Claude) BuildParams(req JSONRequest) (anthropic.MessageNewParams, int, error) {
	var p anthropic.MessageNewParams
	user, err := userPayload(req)
	if err != nil {
		return p, 0, err
	}
	var schema map[string]any
	if err := json.Unmarshal(req.Schema, &schema); err != nil {
		return p, 0, fmt.Errorf("claude: schema is not a JSON object: %w", err)
	}
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = c.cfg.LLM.ExtractMaxTokens
	}
	p = anthropic.MessageNewParams{
		Model:     anthropic.Model(c.model),
		MaxTokens: int64(maxTokens),
		Messages:  []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(string(user)))},
		Thinking:  anthropic.ThinkingConfigParamUnion{OfDisabled: &anthropic.ThinkingConfigDisabledParam{}},
		OutputConfig: anthropic.OutputConfigParam{
			Effort: anthropic.OutputConfigEffortLow,
			Format: anthropic.JSONOutputFormatParam{Schema: schema},
		},
	}
	if req.System != "" {
		p.System = []anthropic.TextBlockParam{{Text: req.System, CacheControl: anthropic.NewCacheControlEphemeralParam()}}
	}
	return p, len(req.System) + len(user), nil
}

// IsSpendLimit reports whether err is a provider spend-limit error: HTTP
// 429 with error_code enforced_spend_limit_reached, or HTTP 402.
func IsSpendLimit(err error) bool {
	var apiErr *anthropic.Error
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.StatusCode == http.StatusPaymentRequired ||
		apiErr.ErrorCode() == anthropic.ErrorCodeEnforcedSpendLimitReached
}

// UsageOf converts SDK usage.
func UsageOf(u anthropic.Usage) Usage {
	return Usage{InputTokens: int(u.InputTokens), OutputTokens: int(u.OutputTokens),
		CacheWriteTokens: int(u.CacheCreationInputTokens), CacheReadTokens: int(u.CacheReadInputTokens)}
}

// MessageOutput checks the stop reason and validates the text of msg.
// refusal and max_tokens wrap ErrInvalidOutput.
func MessageOutput(msg *anthropic.Message, schema json.RawMessage) (json.RawMessage, error) {
	switch msg.StopReason {
	case anthropic.StopReasonRefusal:
		return nil, fmt.Errorf("%w: model refused", ErrInvalidOutput)
	case anthropic.StopReasonMaxTokens, anthropic.StopReasonModelContextWindowExceeded:
		return nil, fmt.Errorf("%w: output incomplete (stop_reason %s)", ErrInvalidOutput, msg.StopReason)
	}
	var sb strings.Builder
	for _, b := range msg.Content {
		if b.Type == "text" {
			sb.WriteString(b.Text)
		}
	}
	return ValidateJSON(schema, []byte(strings.TrimSpace(sb.String())))
}

// CompleteJSON reserves, calls, settles. On a provider error the
// reservation is released; spend-limit errors return ErrSpendLimit.
func (c *Claude) CompleteJSON(ctx context.Context, req JSONRequest) (JSONResponse, error) {
	resp := JSONResponse{Provider: ProviderClaude, Model: c.model}
	params, payload, err := c.BuildParams(req)
	if err != nil {
		return resp, err
	}
	price, err := c.ledger.Price(ctx, c.model)
	if err != nil {
		return resp, err
	}
	est := EstimateCostUSD(price, EstimateInputTokens(payload), int(params.MaxTokens), false)
	ledgerID, err := c.ledger.Reserve(ctx, Reservation{Model: c.model, Purpose: req.Purpose, RunID: req.RunID,
		JobID: req.JobID, EstimateUSD: est})
	if err != nil {
		return resp, err
	}
	resp.LedgerID = &ledgerID
	log := c.log.With("ledger_id", ledgerID, "purpose", req.Purpose, "estimate_usd", est)

	var raw *http.Response
	msg, err := c.client.Messages.New(ctx, params, option.WithResponseInto(&raw))
	if raw != nil {
		resp.RequestID = raw.Header.Get("request-id")
	}
	if err != nil {
		if rerr := c.ledger.Release(ctx, ledgerID, truncate(err.Error(), 500)); rerr != nil {
			log.Error("release reservation", "err", rerr)
		}
		if IsSpendLimit(err) {
			log.Error("provider spend limit reached; not retrying", "err", err)
			return resp, fmt.Errorf("%w: %v", ErrSpendLimit, err)
		}
		return resp, fmt.Errorf("claude messages: %w", err)
	}
	if resp.RequestID == "" {
		resp.RequestID = msg.ID
	}
	resp.Usage = UsageOf(msg.Usage)
	resp.StopReason = string(msg.StopReason)
	cost, serr := c.ledger.Settle(ctx, ledgerID, price, resp.Usage, false, resp.RequestID)
	if serr != nil {
		log.Error("settle ledger", "err", serr)
		return resp, fmt.Errorf("settle ledger %d: %w", ledgerID, serr)
	}
	resp.CostUSD = cost
	out, err := MessageOutput(msg, req.Schema)
	if err != nil {
		return resp, err
	}
	resp.Output = out
	return resp, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
