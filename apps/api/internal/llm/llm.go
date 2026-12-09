// Package llm holds the LLM layer: the Claude client (Haiku, structured
// outputs, Batch API) and the daily budget ledger. This file defines the
// contract shared by the client and its callers (resolution, aspect
// extraction, per-restaurant reasoning).
package llm

import (
	"context"
	"encoding/json"
	"errors"
)

// Provider names.
const (
	ProviderClaude = "claude"
)

// Purpose of a call, recorded in llm_ledger.purpose.
const (
	PurposeResolve   = "resolve"   // which restaurant a mention means
	PurposeExtract   = "extract"   // aspect scores and flags
	PurposeReasoning = "reasoning" // one cited summary per restaurant
)

// JSONRequest asks for one JSON object that validates against Schema.
// Callers never put scraped text in System; scraped text goes in Untrusted
// and is sent JSON-encoded inside a field named untrusted_content.
type JSONRequest struct {
	PromptID  string          // e.g. "extract_v2"
	PromptSHA string          // sha256 hex of the prompt template text
	System    string          // stable instructions (cacheable prefix for Claude)
	Untrusted string          // scraped text; sent JSON-encoded, never as instructions
	Input     any             // trusted structured input (item metadata, candidate restaurants)
	Schema    json.RawMessage // JSON Schema the output must satisfy
	MaxTokens int

	// Accounting (Claude): the client reserves budget for these before calling.
	Purpose string
	RunID   *int64
	JobID   *int64
}

// Usage is token usage as reported by the provider.
type Usage struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens"`
	CacheReadTokens  int `json:"cache_read_tokens"`
}

// JSONResponse is a validated JSON object plus metadata.
type JSONResponse struct {
	Output     json.RawMessage
	Provider   string
	Model      string
	Usage      Usage
	RequestID  string
	StopReason string
	CostUSD    float64 // settled cost
	LedgerID   *int64  // llm_ledger row for Claude calls
}

// JSONCompleter is implemented by the Claude client (and fakes in tests).
type JSONCompleter interface {
	Provider() string
	Model() string
	CompleteJSON(ctx context.Context, req JSONRequest) (JSONResponse, error)
}

// Errors callers branch on.
var (
	// ErrBudgetExhausted: the reserve statement returned zero rows (daily cap
	// or run cap). Callers snooze until IST midnight.
	ErrBudgetExhausted = errors.New("llm budget exhausted")
	// ErrSpendLimit: the provider reported an account spend limit. Never retried.
	ErrSpendLimit = errors.New("provider spend limit reached")
	// ErrNotConfigured: no API key / model configured for this provider.
	ErrNotConfigured = errors.New("llm provider not configured")
	// ErrInvalidOutput: the response did not validate against the schema.
	ErrInvalidOutput = errors.New("llm output failed schema validation")
)
