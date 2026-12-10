package main

import (
	"context"
	"errors"
	"fmt"

	"food-pulse/api/internal/jobs"
	"food-pulse/api/internal/llm"
	"food-pulse/api/internal/llm/planner"
)

// wire attaches area-owned dependencies to deps.Extra before the River client
// and HTTP server are built. api.Server shares the same Extra map.
//
// LLM clients are built once and shared by the enrich workers and the
// planner:
//   - Ollama (OLLAMA_URL + OLLAMA_MODEL) and Claude (ANTHROPIC_API_KEY). An
//     unset one is stored as nil, which turns its tier off; neither
//     constructor contacts its server, so a stopped Ollama never blocks
//     startup (its jobs fail and River retries them).
//   - The planner tries Claude first, then Ollama. With neither configured,
//     POST /api/prompts/plan answers 503 and everything else works.
//
// The SSE event hub is started in serve (main.go): it needs only the pool and
// must stop when HTTP shutdown begins.
func wire(_ context.Context, deps *jobs.Deps) error {
	ollama, err := llm.NewOllama(deps.Cfg, deps.Log)
	switch {
	case errors.Is(err, llm.ErrNotConfigured):
		deps.Log.Info("ollama tier off", "reason", err.Error())
		ollama = nil
	case err != nil:
		return fmt.Errorf("ollama client: %w", err)
	}

	claude, err := llm.NewClaude(deps.Cfg, deps.Pool, deps.Log)
	switch {
	case errors.Is(err, llm.ErrNotConfigured):
		deps.Log.Info("claude tier off", "reason", err.Error())
		claude = nil
	case err != nil:
		return fmt.Errorf("claude client: %w", err)
	}

	// A present key holding nil means "tier off" to the enrich workers; store
	// an untyped nil, never a typed nil pointer inside the interface.
	var plan []llm.JSONCompleter
	deps.Extra[jobs.ExtraClaude] = nil
	deps.Extra[jobs.ExtraOllama] = nil
	if claude != nil {
		deps.Extra[jobs.ExtraClaude] = claude
		plan = append(plan, claude)
	}
	if ollama != nil {
		deps.Extra[jobs.ExtraOllama] = ollama
		plan = append(plan, ollama)
	}
	planner.SetCompleters(deps.Extra, plan...)
	deps.Log.Info("llm wired", "ollama", ollama != nil, "claude", claude != nil, "planner_completers", len(plan))
	return nil
}
