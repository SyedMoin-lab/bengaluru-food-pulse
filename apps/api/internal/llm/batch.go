package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// BatchRequest is one request of a Message Batch.
type BatchRequest struct {
	CustomID string
	Req      JSONRequest
}

// BatchInfo is a batch's processing state.
type BatchInfo struct {
	ID         string
	Status     string // in_progress | canceling | ended
	Processing int
	Succeeded  int
	Errored    int
	Canceled   int
	Expired    int
	EndedAt    *time.Time
}

// BatchResult is one result line. Type is succeeded | errored | canceled |
// expired; Message is set for succeeded.
type BatchResult struct {
	CustomID string
	Type     string
	Message  *anthropic.Message
	Error    string
}

var customIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// EstimateUSD is the reservation for req (batched: Batch API discount).
func (c *Claude) EstimateUSD(ctx context.Context, req JSONRequest, batched bool) (float64, error) {
	p, payload, err := c.BuildParams(req)
	if err != nil {
		return 0, err
	}
	price, err := c.ledger.Price(ctx, c.model)
	if err != nil {
		return 0, err
	}
	return EstimateCostUSD(price, EstimateInputTokens(payload), int(p.MaxTokens), batched), nil
}

// CreateBatch submits the requests (same shape as CompleteJSON: system with
// cache_control, thinking disabled, effort low, json_schema format, no
// tools) and returns the batch id. Budget must already be reserved.
func (c *Claude) CreateBatch(ctx context.Context, reqs []BatchRequest) (string, error) {
	params := anthropic.MessageBatchNewParams{}
	for _, r := range reqs {
		if !customIDRe.MatchString(r.CustomID) {
			return "", fmt.Errorf("batch: invalid custom_id %q", r.CustomID)
		}
		p, _, err := c.BuildParams(r.Req)
		if err != nil {
			return "", err
		}
		params.Requests = append(params.Requests, anthropic.MessageBatchNewParamsRequest{
			CustomID: r.CustomID,
			Params: anthropic.MessageBatchNewParamsRequestParams{
				Model: p.Model, MaxTokens: p.MaxTokens, Messages: p.Messages, System: p.System,
				Thinking: p.Thinking, OutputConfig: p.OutputConfig,
			},
		})
	}
	b, err := c.client.Messages.Batches.New(ctx, params)
	if err != nil {
		if IsSpendLimit(err) {
			return "", fmt.Errorf("%w: %v", ErrSpendLimit, err)
		}
		return "", fmt.Errorf("create batch: %w", err)
	}
	return b.ID, nil
}

// GetBatch returns the batch's state.
func (c *Claude) GetBatch(ctx context.Context, id string) (BatchInfo, error) {
	b, err := c.client.Messages.Batches.Get(ctx, id, anthropic.MessageBatchGetParams{})
	if err != nil {
		return BatchInfo{}, fmt.Errorf("get batch %s: %w", id, err)
	}
	info := BatchInfo{ID: b.ID, Status: string(b.ProcessingStatus),
		Processing: int(b.RequestCounts.Processing), Succeeded: int(b.RequestCounts.Succeeded),
		Errored: int(b.RequestCounts.Errored), Canceled: int(b.RequestCounts.Canceled), Expired: int(b.RequestCounts.Expired)}
	if !b.EndedAt.IsZero() {
		t := b.EndedAt
		info.EndedAt = &t
	}
	return info, nil
}

// BatchResults streams the results of an ended batch (any order, keyed by
// custom_id) into fn.
func (c *Claude) BatchResults(ctx context.Context, id string, fn func(BatchResult) error) error {
	s := c.client.Messages.Batches.ResultsStreaming(ctx, id, anthropic.MessageBatchResultsParams{})
	defer s.Close()
	for s.Next() {
		cur := s.Current()
		r := BatchResult{CustomID: cur.CustomID, Type: cur.Result.Type}
		switch cur.Result.Type {
		case "succeeded":
			m := cur.Result.Message
			r.Message = &m
		case "errored":
			e, _ := json.Marshal(cur.Result.Error)
			r.Error = string(e)
		}
		if err := fn(r); err != nil {
			return err
		}
	}
	if err := s.Err(); err != nil {
		return fmt.Errorf("batch %s results: %w", id, err)
	}
	return nil
}
