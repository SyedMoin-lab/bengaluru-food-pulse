// Package llm holds the LLM layer: an Ollama client, a Claude client, the
// daily budget ledger, the extractor and the planner. This file defines the
// contract shared by the clients (phase 3, LLM layer) and their callers
// (phase 3, planner and API), so both can be built in parallel.
package llm

import (
	"context"
	"encoding/json"
	"errors"
)

// Provider names.
const (
	ProviderOllama = "ollama"
	ProviderClaude = "claude"
)

// Purpose of a call, recorded in llm_ledger.purpose.
const (
	PurposeExtract = "extract"
	PurposePlan    = "plan"
)

// JSONRequest asks for one JSON object that validates against Schema.
// Callers never put scraped text in System; scraped text goes in Untrusted
// and is sent JSON-encoded inside a field named untrusted_content.
type JSONRequest struct {
	PromptID  string          // e.g. "extract_v1", "plan_v1"
	PromptSHA string          // sha256 hex of the prompt template text
	System    string          // stable instructions (cacheable prefix for Claude)
	Untrusted string          // scraped text (extraction only); never for the planner
	Input     any             // trusted structured input (e.g. the user's prompt, item metadata)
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
	CostUSD    float64 // settled cost (0 for Ollama)
	LedgerID   *int64  // llm_ledger row for Claude calls
}

// JSONCompleter is implemented by the Ollama and Claude clients.
type JSONCompleter interface {
	Provider() string
	Model() string
	CompleteJSON(ctx context.Context, req JSONRequest) (JSONResponse, error)
}

// Errors callers branch on.
var (
	// ErrBudgetExhausted: the reserve statement returned zero rows (daily cap
	// or run cap). Callers snooze until IST midnight or fall back to Ollama.
	ErrBudgetExhausted = errors.New("llm budget exhausted")
	// ErrSpendLimit: the provider reported an account spend limit. Never retried.
	ErrSpendLimit = errors.New("provider spend limit reached")
	// ErrNotConfigured: no API key / model configured for this provider.
	ErrNotConfigured = errors.New("llm provider not configured")
	// ErrInvalidOutput: the response did not validate against the schema.
	ErrInvalidOutput = errors.New("llm output failed schema validation")
)
