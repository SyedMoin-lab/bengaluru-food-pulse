package planner

import "food-pulse/api/internal/config"

// Price is a model_prices row (USD per million tokens).
type Price struct {
	Model         string  `json:"model"`
	InputPerMTok  float64 `json:"input_per_mtok"`
	OutputPerMTok float64 `json:"output_per_mtok"`
}

// EstimateModel is the extraction model the LLM estimate is priced for.
const EstimateModel = "claude-haiku-5-5"

// Blocked is a platform that cannot run now.
type Blocked struct {
	Platform string `json:"platform"`
	Reason   string `json:"reason"`
}

// Estimates is stored in crawl_runs.estimates for prompt runs. Every figure
// is an upper bound: each target is assumed to use all its pages and items.
type Estimates struct {
	Targets                 int       `json:"targets"`
	ArcticShiftRequests     int       `json:"arctic_shift_requests"`
	YouTubeSearchCalls      int       `json:"youtube_search_calls"`
	YouTubeUnits            int       `json:"youtube_units"`
	InstagramCalls          int       `json:"instagram_calls"`
	ExpectedItems           int       `json:"expected_items"`
	LLMModel                string    `json:"llm_model"`
	LLMPerItemUSD           *float64  `json:"llm_per_item_usd"`
	LLMExtractionUSD        *float64  `json:"llm_extraction_usd"`
	PlannerCostUSD          float64   `json:"planner_cost_usd"`
	BlockedPlatforms        []Blocked `json:"blocked_platforms"`
	AssumedInputTokens      int       `json:"assumed_input_tokens_per_item"`
	AssumedOutputTokens     int       `json:"assumed_output_tokens_per_item"`
	YouTubeSearchCallsLeft  *int64    `json:"youtube_search_calls_left,omitempty"`
	ArcticShiftRequestsLeft *int64    `json:"arctic_shift_requests_left,omitempty"`
}

// Unit costs (YouTube Data API v3): search.list = 100 units; channel uploads
// use playlistItems.list + videos.list = 1 unit each per page.
const (
	youtubeSearchUnits  = 100
	youtubeChannelUnits = 2
	extractOutputTokens = 200
	promptOverheadToken = 600 // extract_v1 system prompt + item metadata, approximate
)

// Estimate computes the plan's request counts and cost. price may be nil
// when model_prices has no row for EstimateModel.
func Estimate(cfg config.Config, p Plan, price *Price, plannerCost float64) Estimates {
	pages, items := p.Limits.MaxPages, p.Limits.MaxItems
	e := Estimates{Targets: p.Targets(), LLMModel: EstimateModel, PlannerCostUSD: plannerCost, BlockedPlatforms: []Blocked{}}
	e.ArcticShiftRequests = len(p.Subreddits) * pages
	e.YouTubeSearchCalls = len(p.Queries) * pages
	e.YouTubeUnits = e.YouTubeSearchCalls*youtubeSearchUnits + len(p.YouTubeChannels)*pages*youtubeChannelUnits
	// Hashtags need one ig_hashtag_search lookup before paging.
	e.InstagramCalls = len(p.IGAccounts)*pages + len(p.Hashtags)*(pages+1)
	e.ExpectedItems = e.Targets * items
	e.AssumedInputTokens = cfg.LLM.MaxInputChars/4 + promptOverheadToken
	e.AssumedOutputTokens = extractOutputTokens
	if price != nil {
		per := (float64(e.AssumedInputTokens)*price.InputPerMTok + float64(extractOutputTokens)*price.OutputPerMTok) / 1e6
		total := per * float64(e.ExpectedItems)
		e.LLMPerItemUSD, e.LLMExtractionUSD = &per, &total
	}
	for _, pl := range p.Platforms {
		switch pl {
		case "youtube":
			if cfg.Env.YouTubeAPIKey == "" {
				e.BlockedPlatforms = append(e.BlockedPlatforms, Blocked{pl, "YOUTUBE_API_KEY is not set"})
			}
		case "instagram":
			if cfg.Env.MetaAccessToken == "" || cfg.Env.IGBusinessAccountID == "" {
				e.BlockedPlatforms = append(e.BlockedPlatforms, Blocked{pl, "META_ACCESS_TOKEN or IG_BUSINESS_ACCOUNT_ID is not set"})
			}
		}
	}
	return e
}
