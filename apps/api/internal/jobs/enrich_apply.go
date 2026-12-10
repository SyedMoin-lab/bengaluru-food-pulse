package jobs

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/db"
	"food-pulse/api/internal/geo"
	"food-pulse/api/internal/llm"
	"food-pulse/api/internal/match"
)

// errEnrichStale rolls the apply transaction back when the item changed
// version or was deleted after the model call.
var errEnrichStale = errors.New("enrich: item version changed")

// resolvedMention is one restaurant of an extraction after resolution.
type resolvedMention struct {
	RestaurantID int64   `json:"restaurant_id"`
	Name         string  `json:"name"`
	Created      bool    `json:"created"`
	Similarity   float64 `json:"similarity"`
	Agreement    bool    `json:"agreement"`
	Confidence   float64 `json:"confidence"`
	ReviewStatus string  `json:"review_status"`
	in           llm.ExtractedRestaurant
}

// llmOutput is extractions.output for ollama/claude rows: the normalized
// extraction plus what it resolved to.
type llmOutput struct {
	llm.Extraction
	Resolved     []resolvedMention `json:"resolved"`
	RegionGuess  string            `json:"region_guess,omitempty"`
	RegionID     int64             `json:"region_id,omitempty"`
	InvalidError string            `json:"invalid_output,omitempty"`
	StopReason   string            `json:"stop_reason,omitempty"`
}

// applyInput is one model result to store.
type applyInput struct {
	Item      db.EnrichItem
	Version   int
	Method    string // ollama | claude
	Model     string
	PromptID  string
	PromptSHA string
	Ex        llm.Extraction
	LedgerID  *int64
	Invalid   string // non-empty: the reply failed validation (stored, no mentions)
	Stop      string
}

// applyResult reports what apply wrote.
type applyResult struct {
	Applied  bool // false: an extraction row for this key already existed
	Mentions []resolvedMention
	Region   geo.Resolution
}

// regionGuess picks the region text the LLM reported for the item: the
// first restaurant in the target region with an area or region, else the
// first with any.
func regionGuess(ex llm.Extraction) string {
	pick := func(r llm.ExtractedRestaurant) string {
		parts := []string{}
		for _, s := range []string{r.Area, r.Region} {
			if s = strings.TrimSpace(s); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	}
	for _, r := range ex.Restaurants {
		if g := pick(r); g != "" && r.InTargetRegion {
			return g
		}
	}
	for _, r := range ex.Restaurants {
		if g := pick(r); g != "" {
			return g
		}
	}
	return ""
}

// applyExtraction stores one LLM extraction in tx, idempotently per
// (item_id, version, method, prompt_sha256):
//
//   - takes the process write lock (same order as process_item: advisory
//     lock, then rows), then the version guard: the item must still be at
//     in.Version and not deleted (errEnrichStale otherwise);
//   - if the extraction row exists, writes nothing (Applied=false);
//   - folds the LLM region guess into the item (geo.ApplyLLMGuess);
//   - resolves each restaurant (match.Resolver: existing restaurant or a new
//     candidate) and upserts its mention in restaurant-id order, with
//     agreement when a rule mention already links the same restaurant;
//   - inserts the extractions row (normalized output, confidence,
//     injection_suspected, ledger_id).
func applyExtraction(ctx context.Context, tx pgx.Tx, cc config.Confidence, gaz *geo.Gazetteer, in applyInput) (applyResult, error) {
	var res applyResult
	if err := db.LockProcessWrites(ctx, tx); err != nil {
		return res, err
	}
	version, deleted, err := db.LockEnrichItem(ctx, tx, in.Item.ID)
	if errors.Is(err, db.ErrNotFound) || (err == nil && (deleted || version != in.Version)) {
		return res, errEnrichStale
	}
	if err != nil {
		return res, err
	}
	exists, err := db.LLMExtractionExists(ctx, tx, in.Item.ID, in.Version, in.Method, in.PromptSHA)
	if err != nil || exists {
		return res, err
	}

	out := llmOutput{Extraction: in.Ex, Resolved: []resolvedMention{}, InvalidError: in.Invalid, StopReason: in.Stop}
	res.Region = geo.Resolution{RegionID: in.Item.RegionID, Strength: in.Item.RegionStrength}
	if in.Invalid == "" {
		if g := regionGuess(in.Ex); g != "" && gaz != nil {
			out.RegionGuess = g
			r, _, err := geo.ApplyLLMGuess(ctx, tx, gaz, in.Item.ID, in.Version, g)
			if err != nil {
				return res, fmt.Errorf("apply region guess: %w", err)
			}
			res.Region = r
		}
		out.RegionID = res.Region.RegionID

		rv := match.Resolver{Cfg: cc, Gaz: gaz}
		byID := map[int64]*resolvedMention{}
		for _, r := range in.Ex.Restaurants {
			region := res.Region.RegionID
			if gaz != nil {
				g := strings.Trim(strings.TrimSpace(r.Area)+", "+strings.TrimSpace(r.Region), ", ")
				if g != "" {
					if ev, ok := gaz.ResolveGuess(g, region); ok {
						region = ev.RegionID
					}
				}
			}
			rs, err := rv.Resolve(ctx, tx, match.ResolveInput{Name: r.Name, RegionID: region, Category: llm.MentionCategory(r.Category)})
			if errors.Is(err, match.ErrEmptyName) {
				continue
			}
			if err != nil {
				return res, err
			}
			id := rs.Restaurant.ID
			if prev, ok := byID[id]; ok { // two names for one restaurant: merge dishes
				prev.in.Dishes = append(prev.in.Dishes, r.Dishes...)
				continue
			}
			byID[id] = &resolvedMention{RestaurantID: id, Name: r.Name, Created: rs.Created, Similarity: rs.Similarity, in: r}
		}
		ids := make([]int64, 0, len(byID))
		for id := range byID {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		root := in.Item.ID
		if in.Item.DuplicateOf != nil {
			root = *in.Item.DuplicateOf
		}
		for _, id := range ids {
			m := byID[id]
			agree, err := db.RuleMentionExists(ctx, tx, id, in.Item.ID)
			if err != nil {
				return res, err
			}
			m.Agreement = agree
			mr, err := match.UpsertMention(ctx, tx, cc, gaz, match.MentionInput{
				RestaurantID: id, ItemID: in.Item.ID, Method: in.Method, Model: in.Model, PromptSHA256: in.PromptSHA,
				Similarity: m.Similarity, Agreement: agree, Dishes: m.in.Dishes,
				Sentiment: llm.MentionSentiment(m.in.Sentiment), PriceHint: llm.MentionPriceHint(m.in.PriceHint),
				EvidenceSpan: m.in.EvidenceSpan, ItemRegionID: res.Region.RegionID,
				ItemRegionStrength: res.Region.Strength, ItemRootID: root,
			})
			if err != nil {
				return res, err
			}
			m.Confidence, m.ReviewStatus = mr.Confidence, mr.ReviewStatus
			out.Resolved = append(out.Resolved, *m)
		}
	}
	ok, err := db.InsertLLMExtraction(ctx, tx, db.LLMExtraction{
		ItemID: in.Item.ID, ItemVersion: in.Version, Method: in.Method, Model: in.Model, PromptID: in.PromptID,
		PromptSHA256: in.PromptSHA, Output: out, Confidence: in.Ex.Confidence,
		InjectionSuspected: in.Ex.InjectionSuspected, LedgerID: in.LedgerID,
	})
	if err != nil {
		return res, err
	}
	res.Applied = ok
	res.Mentions = out.Resolved
	return res, nil
}

// calibrationSample is a deterministic sample of items: fnv64a("item:<id>")
// mapped to [0,1) is below rate.
func calibrationSample(itemID int64, rate float64) bool {
	if rate <= 0 {
		return false
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte("item:" + strconv.FormatInt(itemID, 10)))
	return float64(h.Sum64())/float64(^uint64(0)) < rate
}

// escalationReason says why an Ollama result goes on to Claude ("" = no).
func escalationReason(cfg config.LLM, it db.EnrichItem, conf float64) string {
	switch {
	case conf < cfg.OllamaLowConfidence:
		return "ollama_low_confidence"
	case cfg.HighValueMinScore > 0 && it.MetricMax >= float64(cfg.HighValueMinScore):
		return "high_value"
	case calibrationSample(it.ID, cfg.CalibrationSampleRate):
		return "calibration_sample"
	}
	return ""
}
