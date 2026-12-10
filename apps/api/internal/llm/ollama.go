package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"food-pulse/api/internal/config"
)

// Ollama calls a local Ollama server's /api/chat with structured outputs
// (format = the JSON schema), temperature 0 and stream false. It is free:
// no ledger, CostUSD 0.
type Ollama struct {
	baseURL string
	model   string
	http    *http.Client
	log     *slog.Logger
}

// NewOllama builds the client. It never contacts the server (a down Ollama
// must not stop the process); calls fail later and River retries them.
func NewOllama(cfg config.Config, log *slog.Logger) (JSONCompleter, error) {
	o, err := NewOllamaClient(cfg, log)
	if err != nil {
		return nil, err
	}
	return o, nil
}

// NewOllamaClient is NewOllama returning the concrete type.
func NewOllamaClient(cfg config.Config, log *slog.Logger) (*Ollama, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.Env.OllamaURL), "/")
	model := strings.TrimSpace(cfg.Env.OllamaModel)
	if base == "" || model == "" {
		return nil, fmt.Errorf("%w: OLLAMA_URL and OLLAMA_MODEL are required", ErrNotConfigured)
	}
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	timeout := cfg.LLM.OllamaTimeout.Duration
	if timeout <= 0 {
		timeout = 180 * time.Second
	}
	return &Ollama{baseURL: base, model: model, http: &http.Client{Timeout: timeout},
		log: log.With("component", "llm.ollama")}, nil
}

func (o *Ollama) Provider() string { return ProviderOllama }
func (o *Ollama) Model() string    { return o.model }

type ollamaMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ollamaRequest struct {
	Model    string          `json:"model"`
	Messages []ollamaMessage `json:"messages"`
	Stream   bool            `json:"stream"`
	Format   json.RawMessage `json:"format"`
	Options  map[string]any  `json:"options"`
}

type ollamaResponse struct {
	Message         ollamaMessage `json:"message"`
	DoneReason      string        `json:"done_reason"`
	PromptEvalCount int           `json:"prompt_eval_count"`
	EvalCount       int           `json:"eval_count"`
	Error           string        `json:"error"`
}

// ollamaSystem appends the schema to the system prompt: small local models
// follow a schema they can read better than one only enforced by format.
func ollamaSystem(req JSONRequest) string {
	return req.System + "\n\nReply with one JSON object that validates against this JSON Schema:\n" + string(req.Schema)
}

// CompleteJSON sends one chat request and validates the reply.
func (o *Ollama) CompleteJSON(ctx context.Context, req JSONRequest) (JSONResponse, error) {
	resp := JSONResponse{Provider: ProviderOllama, Model: o.model}
	user, err := userPayload(req)
	if err != nil {
		return resp, err
	}
	// num_predict bounds a runaway local model without truncating a full
	// answer: small models are wordier than Claude, so 4x MaxTokens (at least
	// 800). Ollama is free; only latency is at stake.
	opts := map[string]any{"temperature": 0, "num_predict": max(4*req.MaxTokens, 800)}
	body, err := json.Marshal(ollamaRequest{
		Model: o.model,
		Messages: []ollamaMessage{
			{Role: "system", Content: ollamaSystem(req)},
			{Role: "user", Content: string(user)},
		},
		Stream: false, Format: req.Schema, Options: opts,
	})
	if err != nil {
		return resp, err
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, o.baseURL+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return resp, err
	}
	hr.Header.Set("Content-Type", "application/json")
	res, err := o.http.Do(hr)
	if err != nil {
		return resp, fmt.Errorf("ollama chat: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return resp, fmt.Errorf("ollama read: %w", err)
	}
	var or ollamaResponse
	_ = json.Unmarshal(raw, &or)
	if res.StatusCode != http.StatusOK {
		msg := or.Error
		if msg == "" {
			msg = strings.TrimSpace(string(raw))
		}
		return resp, fmt.Errorf("ollama chat: HTTP %d: %s", res.StatusCode, msg)
	}
	resp.Usage = Usage{InputTokens: or.PromptEvalCount, OutputTokens: or.EvalCount}
	resp.StopReason = or.DoneReason
	if or.DoneReason == "length" {
		return resp, fmt.Errorf("%w: ollama stopped at the token limit", ErrInvalidOutput)
	}
	out, err := ValidateJSON(req.Schema, []byte(strings.TrimSpace(or.Message.Content)))
	if err != nil {
		return resp, err
	}
	resp.Output = out
	return resp, nil
}
