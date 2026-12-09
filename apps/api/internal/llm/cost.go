package llm

import (
	"math"

	"bengaluru-food-pulse/api/internal/db"
)

// BytesPerToken is the conservative bytes-per-token ratio used to estimate
// input tokens before a call: est_input_tokens = ceil(len(system + user
// payload in bytes) / 3). English averages about 4 bytes per token; 3 over-
// estimates on purpose (Hinglish, URLs, the datamark rune U+02C6 is 2 bytes),
// so a reservation is rarely smaller than the settled cost.
const BytesPerToken = 3

// EstimateInputTokens returns ceil(bytes/3).
func EstimateInputTokens(payloadBytes int) int {
	if payloadBytes <= 0 {
		return 0
	}
	return (payloadBytes + BytesPerToken - 1) / BytesPerToken
}

// batchFactor is the price multiplier for Batch API requests
// (batch_discount 0.5 = 50% off = 0.5x).
func batchFactor(p db.ModelPrice, batched bool) float64 {
	if !batched {
		return 1
	}
	return 1 - p.BatchDiscount
}

// longFactor is the long-context multiplier when the prompt's input tokens
// exceed the threshold (Haiku 5.5: > 100,000 tokens pays 5x every rate).
func longFactor(p db.ModelPrice, inputTokens int) float64 {
	if p.LongContextThreshold > 0 && inputTokens > p.LongContextThreshold && p.LongContextMultiplier > 0 {
		return p.LongContextMultiplier
	}
	return 1
}

// EstimateCostUSD is the reservation for one call: every estimated input
// token at the higher of the input and cache-write rates (the system prompt
// may be written to the cache) plus max_tokens at the output rate, times the
// long-context and batch multipliers.
func EstimateCostUSD(p db.ModelPrice, estInputTokens, maxTokens int, batched bool) float64 {
	in := math.Max(p.InputPerMTok, p.CacheWritePerMTok)
	usd := (float64(estInputTokens)*in + float64(maxTokens)*p.OutputPerMTok) / 1e6
	return round6(usd * longFactor(p, estInputTokens) * batchFactor(p, batched))
}

// CostUSD is the settled cost from reported usage. Prompt size for the
// long-context rule is input + cache write + cache read tokens. Batch
// discounts stack with the cache multipliers.
func CostUSD(p db.ModelPrice, u Usage, batched bool) float64 {
	usd := (float64(u.InputTokens)*p.InputPerMTok +
		float64(u.CacheWriteTokens)*p.CacheWritePerMTok +
		float64(u.CacheReadTokens)*p.CacheReadPerMTok +
		float64(u.OutputTokens)*p.OutputPerMTok) / 1e6
	prompt := u.InputTokens + u.CacheWriteTokens + u.CacheReadTokens
	return round6(usd * longFactor(p, prompt) * batchFactor(p, batched))
}

// round6 rounds to the ledger's numeric(12,6) precision, rounding up so a
// stored cost is never below the computed one.
func round6(f float64) float64 { return math.Ceil(f*1e6-1e-9) / 1e6 }
