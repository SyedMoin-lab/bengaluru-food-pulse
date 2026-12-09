package main

import (
	"context"
	"errors"
	"fmt"

	"bengaluru-food-pulse/api/internal/jobs"
	"bengaluru-food-pulse/api/internal/llm"
)

// wire builds the LLM client. Claude Haiku is the only model; without
// ANTHROPIC_API_KEY the score queue leaves items unscored and says why.
func wire(_ context.Context, deps *jobs.Deps) error {
	claude, err := llm.NewClaude(deps.Cfg, deps.Pool, deps.Log)
	switch {
	case errors.Is(err, llm.ErrNotConfigured):
		deps.Log.Info("claude off", "reason", err.Error())
		claude = nil
	case err != nil:
		return fmt.Errorf("claude client: %w", err)
	}
	deps.Extra[jobs.ExtraClaude] = nil
	if claude != nil {
		deps.Extra[jobs.ExtraClaude] = claude
	}
	deps.Log.Info("llm wired", "claude", claude != nil)
	return nil
}
