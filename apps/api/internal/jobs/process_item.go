package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"food-pulse/api/internal/config"
	"food-pulse/api/internal/db"
	"food-pulse/api/internal/geo"
	"food-pulse/api/internal/match"
	"food-pulse/api/internal/pipeline"
)

// JobInserter is the part of the River client the process worker needs to
// hand an item to the LLM tier inside its transaction. *Client satisfies it;
// tests inject their own.
type JobInserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// Rule extraction identity (extractions.prompt_id / prompt_sha256 for
// method alias and trigram). Bump RulesVersion when the rules change, so a
// reprocess writes new extraction rows instead of overwriting old ones.
const (
	RulesPromptID = "rules_v1"
	RulesVersion  = "food-pulse rules_v1: " + pipeline.Version +
		"; alias index + pg_trgm % scanner on approved restaurants; food lexicon v1; logistic confidence v1"
	// EnrichTier is the first LLM tier for ambiguous items.
	EnrichTier = "ollama"
)

// RulesPromptSHA256 is hex(sha256(RulesVersion)).
var RulesPromptSHA256 = func() string {
	s := sha256.Sum256([]byte(RulesVersion))
	return hex.EncodeToString(s[:])
}()

// Process outcomes.
const (
	OutcomeProcessed  = "processed"
	OutcomeMissing    = "skipped_missing"
	OutcomeDeleted    = "skipped_deleted"
	OutcomeDone       = "skipped_done"
	OutcomeVersion    = "skipped_version"
	OutcomeSuperseded = "superseded"
)

// errSuperseded rolls the transaction back when the conditional item update
// finds a newer version (or a concurrent job) got there first.
var errSuperseded = errors.New("process: item superseded")

type processor struct {
	cfg  config.Config
	pool *pgxpool.Pool
	log  *slog.Logger
	gaz  *geo.Cache
	idx  *match.IndexCache
	// inserter replaces ClientFrom(ctx) when set (tests).
	inserter JobInserter
}

func newProcessor(d *Deps) *processor {
	log := d.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &processor{
		cfg:  d.Cfg,
		pool: d.Pool,
		log:  log.With("component", "process"),
		gaz:  GeoCache(d),
		idx:  RestaurantIndex(d),
	}
}

// processResult describes one run of the process job.
type processResult struct {
	Outcome      string
	Region       geo.Resolution
	Dedup        pipeline.DedupResult
	Scan         match.ScanResult
	Mentions     map[int64]match.MentionResult
	Food         match.FoodResult
	EnrichReason string
	Enqueued     bool
}

// ruleOutput is the extractions.output of a rule row. The duplicate link is
// not copied here: it depends on the order other items are processed in, and
// items.duplicate_of is the authoritative (and kept current) value.
type ruleOutput struct {
	Rules        string            `json:"rules"`
	Hits         []ruleHit         `json:"hits"`
	Food         *match.FoodResult `json:"food,omitempty"`
	Region       *geo.Resolution   `json:"region,omitempty"`
	EnrichReason string            `json:"enrich_reason,omitempty"`
}

type ruleHit struct {
	match.Hit
	Confidence   float64 `json:"confidence"`
	ReviewStatus string  `json:"review_status"`
}

// process runs the pipeline for one item version. It skips (returns nil)
// when the item is gone or deleted, when its stored version is not
// args.Version (a job for the newer version will run), and when the version
// is already processed (unless force, used by tests to prove idempotency).
// Everything it writes (item columns, duplicate links, mentions,
// restaurant counts, extraction rows, the enrich job) commits in one
// transaction.
func (p *processor) process(ctx context.Context, args ProcessItemArgs, jobID int64, ins JobInserter, force bool) (processResult, error) {
	var res processResult
	log := p.log.With("run_id", args.RunID, "job_id", jobID, "item_id", args.ItemID)

	it, err := db.GetProcessingItem(ctx, p.pool, args.ItemID)
	if errors.Is(err, db.ErrNotFound) {
		log.Info("item not found; skipping")
		res.Outcome = OutcomeMissing
		return res, nil
	}
	if err != nil {
		return res, err
	}
	log = log.With("platform", it.Platform)
	switch {
	case it.Deleted:
		res.Outcome = OutcomeDeleted
	case it.Version != args.Version:
		res.Outcome = OutcomeVersion
	case !force && it.ProcessedVersion >= args.Version:
		res.Outcome = OutcomeDone
	}
	if res.Outcome != "" {
		log.Info("process skipped", "outcome", res.Outcome, "version", args.Version,
			"stored_version", it.Version, "processed_version", it.ProcessedVersion)
		return res, nil
	}

	out, err := pipeline.Run(pipeline.Input{
		Title: it.Title, BodyRaw: it.BodyRaw, BodyFormat: it.BodyFormat, URL: it.URL,
		Links: it.Links, Images: it.Images,
	})
	if err != nil {
		return res, fmt.Errorf("pipeline: %w", err)
	}
	gaz, err := p.gaz.Get(ctx)
	if err != nil {
		return res, fmt.Errorf("gazetteer: %w", err)
	}
	targets, err := db.ItemTargetRegionIDs(ctx, p.pool, it.ID, it.ParentItemID)
	if err != nil {
		return res, err
	}
	res.Region = gaz.Resolve(geo.Input{
		PlatformLocation: it.PlatformLocation, TargetRegionIDs: targets, Text: out.ScanText, Tokens: out.Tokens,
	})
	ix, err := p.idx.Get(ctx)
	if err != nil {
		return res, fmt.Errorf("restaurant index: %w", err)
	}
	res.Food = match.ScoreFood(out.Tokens)
	cc := p.cfg.Confidence

	err = db.InTx(ctx, p.pool, func(tx pgx.Tx) error {
		scan, err := match.Scan(ctx, tx, ix, gaz, match.ScanInput{
			Text: out.ScanText, Tokens: out.Tokens, RegionID: res.Region.RegionID, MinSimilarity: cc.MinTrigramSimilarity,
		})
		if err != nil {
			return err
		}
		res.Scan = scan

		// Write phase: serialized across process workers (see db.ProcessLockKey).
		if err := db.LockProcessWrites(ctx, tx); err != nil {
			return err
		}
		dup, err := pipeline.FindDuplicates(ctx, tx, p.cfg.Dedup, it.ID, out.Title, out)
		if err != nil {
			return err
		}
		res.Dedup = dup
		// Duplicate links first: source counts computed below count
		// distinct duplicate roots, so they must see this decision.
		relinked, err := pipeline.ApplyDedup(ctx, tx, it.ID, dup)
		if err != nil {
			return err
		}

		keep := make([]int64, 0, len(scan.Merged))
		for _, h := range scan.Merged {
			keep = append(keep, h.RestaurantID)
		}
		stale, err := match.DeleteStaleRuleMentions(ctx, tx, it.ID, keep)
		if err != nil {
			return err
		}
		res.Mentions = map[int64]match.MentionResult{}
		best := 0.0
		for _, h := range scan.Merged { // sorted by restaurant id
			mr, err := match.UpsertMention(ctx, tx, cc, gaz, match.MentionInput{
				RestaurantID: h.RestaurantID, ItemID: it.ID, Method: h.Method, PromptSHA256: RulesPromptSHA256,
				Similarity: h.Similarity, Agreement: h.Agreement, Dishes: h.Dishes, EvidenceSpan: h.Evidence,
				ItemRegionID: res.Region.RegionID, ItemRegionStrength: res.Region.Strength, ItemRootID: dup.Root,
			})
			if err != nil {
				return err
			}
			res.Mentions[h.RestaurantID] = mr
			best = max(best, mr.Confidence)
		}
		// Restaurants whose counts may have changed without a mention
		// upsert: stale mentions removed, or items re-linked by dedup.
		affected, err := match.RestaurantsMentionedBy(ctx, tx, relinked)
		if err != nil {
			return err
		}
		refresh := map[int64]bool{}
		for _, id := range append(stale, affected...) {
			if _, done := res.Mentions[id]; !done {
				refresh[id] = true
			}
		}
		for _, id := range sortedIDs(refresh) {
			if _, err := match.RefreshRestaurant(ctx, tx, cc, id); err != nil {
				return err
			}
		}

		res.EnrichReason = match.EnrichReason(res.Food, best, cc.ApproveAt, out.WordCount, dup.DuplicateOf != nil)
		if err := p.writeExtractions(ctx, tx, it.ID, it.Version, &res); err != nil {
			return err
		}
		if res.EnrichReason != "" {
			enq, err := p.enqueueEnrich(ctx, tx, ins, log, EnrichLLMArgs{
				ItemID: it.ID, Version: it.Version, Tier: EnrichTier, Reason: res.EnrichReason, RunID: args.RunID,
			})
			if err != nil {
				return err
			}
			res.Enqueued = enq
		}

		var simhash *int64
		if out.HasSimhash() {
			v := int64(out.Simhash)
			simhash = &v
		}
		pi := db.ProcessedItem{
			ID: it.ID, Version: it.Version, BodyMD: out.BodyMD, BodyText: out.BodyText, Links: out.Links,
			Images: out.Images, ContentHash: out.ContentHash, Simhash: simhash, WordCount: out.WordCount,
			DuplicateOf: dup.DuplicateOf, RegionMethod: res.Region.Method, FoodScore: res.Food.Score,
			FoodRelated: res.Food.Related, FoodTerms: res.Food.Terms, EnrichReason: res.EnrichReason,
		}
		if res.Region.RegionID != 0 {
			id, s := res.Region.RegionID, res.Region.Strength
			pi.RegionID, pi.RegionStrength = &id, &s
		}
		saved, err := db.SaveProcessedItem(ctx, tx, pi, force)
		if err != nil {
			return err
		}
		if !saved {
			return errSuperseded
		}
		return nil
	})
	if errors.Is(err, errSuperseded) {
		res.Outcome = OutcomeSuperseded
		log.Info("process superseded by a newer version or job; rolled back", "version", args.Version)
		return res, nil
	}
	if err != nil {
		return res, err
	}
	res.Outcome = OutcomeProcessed
	log.Info("item processed", "version", it.Version, "words", out.WordCount, "region_id", res.Region.RegionID,
		"region_method", res.Region.Method, "mentions", len(res.Mentions), "duplicate_of", res.Dedup.DuplicateOf,
		"food_score", res.Food.Score, "enrich", res.EnrichReason != "", "enqueued", res.Enqueued)
	return res, nil
}

// enqueueEnrich inserts the enrich_llm job in tx and reports whether a new
// job was inserted. River uniqueness on (item_id, version, tier) makes a
// repeat a no-op. While the LLM layer has
// not registered its worker, the client rejects the kind
// (UnknownJobKindError): that is logged and processing still commits, with
// items.enrich_reason set so the item can be backfilled.
func (p *processor) enqueueEnrich(ctx context.Context, tx pgx.Tx, ins JobInserter, log *slog.Logger, args EnrichLLMArgs) (bool, error) {
	if ins == nil {
		log.Warn("no job client; enrich job not inserted", "reason", args.Reason)
		return false, nil
	}
	r, err := ins.InsertTx(ctx, tx, args, nil)
	var unknown *rivertype.UnknownJobKindError
	if errors.As(err, &unknown) {
		log.Warn("enrich_llm worker not registered; enrich job not inserted (items.enrich_reason kept for backfill)",
			"reason", args.Reason)
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("insert enrich job: %w", err)
	}
	// A repeat (same item, version and tier) is skipped by River's
	// uniqueness: not a new job.
	return r != nil && !r.UniqueSkippedAsDuplicate, nil
}

// writeExtractions stores one row per rule method (alias, trigram) for this
// item version. The alias row also carries the rule summary (food score,
// region decision, enrichment reason).
func (p *processor) writeExtractions(ctx context.Context, tx pgx.Tx, itemID int64, version int, res *processResult) error {
	toRule := func(hits []match.Hit) ([]ruleHit, *float64) {
		out := make([]ruleHit, 0, len(hits))
		var best *float64
		for _, h := range hits {
			mr := res.Mentions[h.RestaurantID]
			out = append(out, ruleHit{Hit: h, Confidence: mr.Confidence, ReviewStatus: mr.ReviewStatus})
			if best == nil || mr.Confidence > *best {
				c := mr.Confidence
				best = &c
			}
		}
		return out, best
	}
	food, region := res.Food, res.Region
	aliasHits, aliasBest := toRule(res.Scan.Alias)
	trigHits, trigBest := toRule(res.Scan.Trigram)
	rows := []db.RuleExtraction{
		{Method: match.MethodAlias, Confidence: aliasBest, Output: ruleOutput{
			Rules: RulesPromptID, Hits: aliasHits, Food: &food, Region: &region, EnrichReason: res.EnrichReason,
		}},
		{Method: match.MethodTrigram, Confidence: trigBest, Output: ruleOutput{Rules: RulesPromptID, Hits: trigHits}},
	}
	for _, r := range rows {
		r.ItemID, r.ItemVersion, r.PromptID, r.PromptSHA256 = itemID, version, RulesPromptID, RulesPromptSHA256
		if err := db.UpsertRuleExtraction(ctx, tx, r); err != nil {
			return err
		}
	}
	return nil
}

func sortedIDs(m map[int64]bool) []int64 {
	out := make([]int64, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}
