package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"bengaluru-food-pulse/api/internal/config"
	"bengaluru-food-pulse/api/internal/connectors"
	"bengaluru-food-pulse/api/internal/connectors/arcticshift"
	"bengaluru-food-pulse/api/internal/llm"
	"bengaluru-food-pulse/api/internal/match"
	"bengaluru-food-pulse/api/internal/model"
	"bengaluru-food-pulse/api/internal/pipeline"
	"bengaluru-food-pulse/api/internal/ratelimit"
	"bengaluru-food-pulse/api/internal/score"
	"bengaluru-food-pulse/api/prompts"
)

// The mentions command is the end-to-end pipeline: search Arctic Shift for
// each restaurant's aliases, dedupe, read each post with Claude Haiku
// (aspects and flags), weight, score and export a public snapshot. Fetched
// posts and model readings are cached in data/cache, so a rerun only asks
// for what is missing.

const (
	maxPostsPerRestaurant = 40
	listingPages          = 30 // 100 posts a page, 5-15 s a page under the rate limits
	llmWorkers            = 6
	snippetChars          = 300
)

var (
	promoRe     = regexp.MustCompile(`(?i)(#ad\b|#sponsored|#collab|paid partnership|use (my )?code|discount code|promo code|link in bio|giveaway|dm (us|to order)|order now|book (your table )?now)`)
	injectionRe = regexp.MustCompile(`(?i)(ignore (all |the )?(previous|above|prior) instructions|disregard (the|all) (above|instructions)|system prompt|you are now)`)
	foodRe      = regexp.MustCompile(`(?i)\b(food|eat|ate|restaurant|biryani|dosa|idli|coffee|cafe|beer|pub|brew|dessert|ice ?cream|sundae|cake|burger|pizza|meals?|lunch|dinner|breakfast|menu|dish|tasty|taste|delicious|kebab|chicken|mutton|veg)\b`)
)

type cachedPosts struct {
	Listing map[string][]arcticshift.Post `json:"listing"` // subreddit -> posts, newest first
	Oldest  map[string]time.Time          `json:"oldest"`  // subreddit -> paging cursor
	Done    map[string]bool               `json:"done"`    // subreddit -> reached the window start
	Posts   map[string][]arcticshift.Post `json:"-"`       // restaurant -> posts naming it
}

// aliasIn reports whether alias occurs in text as whole words.
func aliasIn(text, alias string) bool {
	for i := 0; ; {
		j := strings.Index(text[i:], alias)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(alias)
		if (start == 0 || !isWordByte(text[start-1])) && (end == len(text) || !isWordByte(text[end])) {
			return true
		}
		i = start + 1
	}
}

func isWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_'
}

type aspectReading struct {
	Score   int    `json:"score"`
	Quote   string `json:"quote"`
	GlossEN string `json:"gloss_en"`
}

type reading struct {
	AboutRestaurant float64                   `json:"about_restaurant"`
	Aspects         map[string]*aspectReading `json:"aspects"`
	Overall         *int                      `json:"overall"`
	EvidenceQuote   string                    `json:"evidence_quote"`
	GlossEN         string                    `json:"gloss_en"`
	Sarcasm         bool                      `json:"sarcasm"`
	Promotional     bool                      `json:"promotional"`
	PromoReason     string                    `json:"promo_reason"`
	FirstHand       bool                      `json:"first_hand"`
	IsQuestion      bool                      `json:"is_question"`
	Language        string                    `json:"language"`
	Transliterated  bool                      `json:"transliterated"`
	Confidence      float64                   `json:"confidence"`
}

var aspectNames = []string{"quality", "value", "taste", "service", "ambience", "consistency"}

func readingSchema() json.RawMessage {
	level := map[string]any{"type": "integer", "enum": []int{-2, -1, 0, 1, 2}}
	aspect := map[string]any{"anyOf": []any{
		map[string]any{"type": "object", "additionalProperties": false, "required": []string{"score", "quote", "gloss_en"},
			"properties": map[string]any{"score": level, "quote": map[string]any{"type": "string"}, "gloss_en": map[string]any{"type": "string"}}},
		map[string]any{"type": "null"},
	}}
	aspects := map[string]any{}
	for _, a := range aspectNames {
		aspects[a] = aspect
	}
	str := map[string]any{"type": "string"}
	boolean := map[string]any{"type": "boolean"}
	num := map[string]any{"type": "number"}
	s := map[string]any{
		"type": "object", "additionalProperties": false,
		"required": []string{"about_restaurant", "aspects", "overall", "evidence_quote", "gloss_en", "sarcasm", "promotional",
			"promo_reason", "first_hand", "is_question", "language", "transliterated", "confidence"},
		"properties": map[string]any{
			"about_restaurant": num,
			"aspects":          map[string]any{"type": "object", "additionalProperties": false, "required": aspectNames, "properties": aspects},
			"overall":          map[string]any{"anyOf": []any{level, map[string]any{"type": "null"}}},
			"evidence_quote":   str, "gloss_en": str, "sarcasm": boolean, "promotional": boolean, "promo_reason": str,
			"first_hand": boolean, "is_question": boolean,
			"language":       map[string]any{"type": "string", "enum": []string{"en", "hi", "kn", "mixed"}},
			"transliterated": boolean, "confidence": num,
		},
	}
	b, _ := json.Marshal(s)
	return b
}

// mentionsCmd runs the pipeline and writes apps/web/public-data/restaurants.json.
func mentionsCmd(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, log *slog.Logger) error {
	root := filepath.Join("..", "..")
	cacheDir := filepath.Join(root, "data", "cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return err
	}
	if err := seed(ctx, pool, log); err != nil {
		return err
	}
	cat, err := match.ParseCatalogue()
	if err != nil {
		return err
	}
	if cfg.Env.AuthorHashSalt == "" {
		return errors.New("AUTHOR_HASH_SALT is not set: authors are only ever stored hashed")
	}

	// 1. Collect: page newest-first through each food subreddit and keep the
	// posts that name a restaurant (Arctic Shift's keyword search kept timing
	// out, the plain listing does not).
	postsPath := filepath.Join(cacheDir, "posts.json")
	var cp cachedPosts
	_ = readJSON(postsPath, &cp)
	if cp.Listing == nil {
		cp.Listing, cp.Oldest, cp.Done = map[string][]arcticshift.Post{}, map[string]time.Time{}, map[string]bool{}
	}
	store := ratelimit.DBStore{Q: pool}
	gates := ratelimit.NewGates(cfg, ratelimit.GateOptions{Clock: ratelimit.RealClock{}, Quota: store, Breakers: store, Log: log})
	hc := connectors.NewHTTPClient(cfg.ArcticShift.RequestTimeout.Duration, cfg.Env.ContactEmail, nil)
	as, err := arcticshift.New(arcticshift.Options{
		BaseURL: cfg.ArcticShift.BaseURL, HTTP: hc, ContactEmail: cfg.Env.ContactEmail, Gate: gates[model.Reddit],
		Config: cfg.ArcticShift, Overlap: cfg.Incremental.Overlap.Duration,
		InitialLookback: cfg.Incremental.InitialLookback.Duration, Log: log,
	})
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	after := now.AddDate(-3, 0, 0)
	subs := []struct {
		name     string
		maxPages int
	}{{"bangalorefoodies", listingPages}, {"BangaloreFood", listingPages / 2}}
	if v := os.Getenv("LIST_PAGES"); v != "" { // LIST_PAGES=0 reads and scores the cache only
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("LIST_PAGES: %w", err)
		}
		subs[0].maxPages, subs[1].maxPages = n, n/2
	}
	for _, s := range subs {
		for page := 0; page < s.maxPages && !cp.Done[s.name]; page++ {
			before := now
			if t, ok := cp.Oldest[s.name]; ok {
				before = t
			}
			var posts []arcticshift.Post
			for try := 0; try < 4; try++ {
				posts, err = as.ListPosts(ctx, s.name, after, before, 100)
				if !errors.Is(err, arcticshift.ErrCountUnsupported) {
					break
				}
				log.Info("arctic shift asked us to slow down; waiting 20s", "subreddit", s.name, "try", try+1)
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(20 * time.Second):
				}
			}
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				log.Warn("listing failed; stopping this subreddit", "subreddit", s.name, "err", err)
				break
			}
			if len(posts) == 0 {
				cp.Done[s.name] = true
				break
			}
			cp.Listing[s.name] = append(cp.Listing[s.name], posts...)
			cp.Oldest[s.name] = posts[len(posts)-1].Created
			if err := writeJSON(postsPath, cp); err != nil {
				return err
			}
			log.Info("listed", "subreddit", s.name, "page", page+1, "posts", len(cp.Listing[s.name]),
				"oldest", cp.Oldest[s.name].Format("2006-01-02"))
		}
	}
	cp.Posts = map[string][]arcticshift.Post{}
	for _, r := range cat {
		for _, posts := range cp.Listing {
			for _, p := range posts {
				lower := strings.ToLower(p.Title + "\n\n" + p.Selftext)
				for _, a := range r.Aliases {
					if aliasIn(lower, strings.ToLower(a.Alias)) {
						cp.Posts[r.Name] = append(cp.Posts[r.Name], p)
						break
					}
				}
			}
		}
	}

	// 2. Pick, dedupe and prepare mentions.
	type mention struct {
		r         match.SeedRestaurant
		p         arcticshift.Post
		text      string
		clearHit  bool
		duplicate bool
		author    string
		key       string
	}
	var all []*mention
	stats := map[string]int{}
	for _, r := range cat {
		posts := cp.Posts[r.Name]
		sort.SliceStable(posts, func(i, j int) bool { return posts[i].Created.Before(posts[j].Created) })
		seenID := map[string]bool{}
		var ms []*mention
		exact := map[string]bool{}
		var hashes []uint64
		for _, p := range posts {
			if seenID[p.ID] {
				continue
			}
			seenID[p.ID] = true
			text := strings.TrimSpace(p.Title + "\n\n" + p.Selftext)
			lower := strings.ToLower(text)
			hitClear, hitAny := false, false
			for _, a := range r.Aliases {
				if aliasIn(lower, strings.ToLower(a.Alias)) {
					hitAny = true
					if !a.NeedsContext {
						hitClear = true
					}
				}
			}
			if !hitAny || (!hitClear && !foodRe.MatchString(text)) {
				stats["no_alias_in_text"]++
				continue // an ambiguous name needs food context nearby
			}
			if injectionRe.MatchString(text) {
				log.Warn("possible prompt injection in post (kept as data)", "post", p.ID)
				stats["injection_suspected"]++
			}
			m := &mention{r: r, p: p, text: text, clearHit: hitClear}
			norm := strings.Join(strings.Fields(lower), " ")
			sum := sha256.Sum256([]byte(norm))
			h := pipeline.Simhash(strings.Fields(norm))
			if exact[hex.EncodeToString(sum[:])] {
				m.duplicate = true
			}
			for _, o := range hashes {
				if len(strings.Fields(norm)) >= 8 && pipeline.Hamming(o, h) <= cfg.Dedup.MaxHamming {
					m.duplicate = true
				}
			}
			exact[hex.EncodeToString(sum[:])] = true
			hashes = append(hashes, h)
			if p.Author != "" && p.Author != "[deleted]" {
				as := sha256.Sum256([]byte(cfg.Env.AuthorHashSalt + "|" + strings.ToLower(p.Author)))
				m.author = hex.EncodeToString(as[:8])
			}
			m.key = r.Name + "|" + p.ID
			ms = append(ms, m)
		}
		// Keep the newest posts.
		if len(ms) > maxPostsPerRestaurant {
			ms = ms[len(ms)-maxPostsPerRestaurant:]
		}
		all = append(all, ms...)
	}

	// 3. Read each mention with Haiku (cached).
	prompt, err := prompts.Get("extract_v2")
	if err != nil {
		return err
	}
	sys, promptSHA := prompt.Text, prompt.SHA256
	readPath := filepath.Join(cacheDir, "readings.json")
	readings := map[string]reading{}
	_ = readJSON(readPath, &readings)
	cacheKey := func(m *mention) string { return promptSHA[:12] + "|" + m.key }
	claude, err := llm.NewClaude(cfg, pool, log)
	if err != nil && !errors.Is(err, llm.ErrNotConfigured) {
		return err
	}
	var mu sync.Mutex
	var spent float64
	work := make(chan *mention)
	var wg sync.WaitGroup
	var budgetHit bool
	for range llmWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for m := range work {
				untrusted := m.text
				if len(untrusted) > cfg.LLM.MaxInputChars {
					untrusted = untrusted[:cfg.LLM.MaxInputChars]
				}
				aliases := []string{}
				for _, a := range m.r.Aliases {
					aliases = append(aliases, a.Alias)
				}
				resp, err := claude.CompleteJSON(ctx, llm.JSONRequest{
					PromptID: "extract_v2", PromptSHA: promptSHA, System: sys, Untrusted: untrusted,
					Input:  map[string]any{"restaurant": m.r.Name, "area": m.r.Area, "category": m.r.Category, "aliases": aliases},
					Schema: readingSchema(), MaxTokens: 700, Purpose: llm.PurposeExtract,
				})
				if err != nil {
					if errors.Is(err, llm.ErrBudgetExhausted) || errors.Is(err, llm.ErrSpendLimit) {
						mu.Lock()
						budgetHit = true
						mu.Unlock()
					}
					log.Warn("reading failed", "mention", m.key, "err", err)
					continue
				}
				var rd reading
				if err := json.Unmarshal(resp.Output, &rd); err != nil {
					log.Warn("reading did not parse", "mention", m.key, "err", err)
					continue
				}
				mu.Lock()
				readings[cacheKey(m)] = rd
				spent += resp.CostUSD
				if len(readings)%10 == 0 {
					_ = writeJSON(readPath, readings)
				}
				mu.Unlock()
			}
		}()
	}
	asked := 0
	for _, m := range all {
		if _, ok := readings[cacheKey(m)]; ok || m.duplicate || claude == nil {
			continue
		}
		mu.Lock()
		stop := budgetHit
		mu.Unlock()
		if stop {
			log.Warn("LLM budget reached; the rest stay unread")
			break
		}
		asked++
		work <- m
	}
	close(work)
	wg.Wait()
	if err := writeJSON(readPath, readings); err != nil {
		return err
	}
	log.Info("readings", "asked", asked, "cached_total", len(readings), "spent_usd", spent)

	// 4. Weight and score.
	type outMention struct {
		ID          string                    `json:"id"`
		Subreddit   string                    `json:"subreddit"`
		URL         string                    `json:"url"`
		PostedAt    time.Time                 `json:"posted_at"`
		Snippet     string                    `json:"snippet"`
		Rating      *float64                  `json:"rating"`
		Overall     *int                      `json:"overall"`
		Aspects     map[string]*aspectReading `json:"aspects"`
		Quote       string                    `json:"evidence_quote"`
		Gloss       string                    `json:"gloss_en"`
		Flags       map[string]any            `json:"flags"`
		Factors     score.Factors             `json:"factors"`
		Weight      float64                   `json:"weight"`
		Excluded    string                    `json:"excluded,omitempty"`
		Duplicate   bool                      `json:"duplicate"`
		AuthorShort string                    `json:"-"`
	}
	type outRestaurant struct {
		Slug      string              `json:"slug"`
		Name      string              `json:"name"`
		Area      string              `json:"area"`
		Category  string              `json:"category"`
		Instagram string              `json:"instagram,omitempty"`
		Website   string              `json:"website,omitempty"`
		Result    score.Result        `json:"result"`
		Aspects   map[string]*float64 `json:"aspects"`
		Mentions  []outMention        `json:"mentions"`
	}
	byRest := map[string][]*mention{}
	for _, m := range all {
		byRest[m.r.Name] = append(byRest[m.r.Name], m)
	}
	var rests []outRestaurant
	var cityPts []score.Point
	pts := map[string][]score.Point{}
	for _, r := range cat {
		ms := byRest[r.Name]
		authors := make([]string, len(ms))
		times := make([]time.Time, len(ms))
		for i, m := range ms {
			authors[i], times[i] = m.author, m.p.Created
		}
		caps := score.AuthorCaps(authors, times)
		or := outRestaurant{Slug: slugify(r.Name), Name: r.Name, Area: r.Area, Category: r.Category,
			Instagram: r.Instagram, Website: r.Website, Aspects: map[string]*float64{}}
		aspSum, aspW := map[string]float64{}, map[string]float64{}
		for i, m := range ms {
			om := outMention{ID: m.p.ID, Subreddit: m.p.Subreddit, PostedAt: m.p.Created, Duplicate: m.duplicate,
				URL:     "https://www.reddit.com/r/" + m.p.Subreddit + "/comments/" + m.p.ID + "/",
				Snippet: snippet(m.text, snippetChars)}
			rd, ok := readings[cacheKey(m)]
			f := score.Factors{Resolution: 0.6, Extraction: 0, FirstHand: 1, Promo: 1, Duplicate: 1, AuthorCap: caps[i],
				Recency: round3(score.Recency(m.p.Created, now))}
			if m.clearHit {
				f.Resolution = 1
			}
			if m.duplicate {
				f.Duplicate = 0
				om.Excluded = "copy of an earlier post"
			}
			if ok {
				about := clamp01(rd.AboutRestaurant)
				f.Resolution = round3(f.Resolution * about)
				f.Extraction = round3(clamp01(rd.Confidence))
				switch {
				case rd.IsQuestion:
					f.FirstHand = 0.3
				case !rd.FirstHand:
					f.FirstHand = 0.5
				}
				promo := rd.Promotional || promoRe.MatchString(m.text) ||
					(r.Instagram != "" && strings.Contains(strings.ToLower(m.text), "@"+strings.ToLower(r.Instagram)))
				if promo {
					f.Promo = 0.1
					stats["promotional"]++
				}
				om.Overall, om.Aspects, om.Quote, om.Gloss = rd.Overall, rd.Aspects, rd.EvidenceQuote, rd.GlossEN
				om.Flags = map[string]any{"sarcasm": rd.Sarcasm, "promotional": promo, "promo_reason": rd.PromoReason,
					"first_hand": rd.FirstHand, "is_question": rd.IsQuestion, "language": rd.Language, "transliterated": rd.Transliterated}
				if about < 0.5 {
					om.Excluded = "not about this restaurant"
					f.Resolution = 0
				}
				if rt, ok := mentionRating(rd); ok {
					om.Rating = &rt
				} else if om.Excluded == "" {
					om.Excluded = "no opinion"
				}
			} else if om.Excluded == "" {
				om.Excluded = "not read"
			}
			om.Factors = f
			om.Weight = round3(f.Weight())
			if om.Rating != nil && om.Weight > 0 && om.Excluded == "" {
				p := score.Point{Rating: *om.Rating, Weight: om.Weight}
				pts[r.Name] = append(pts[r.Name], p)
				cityPts = append(cityPts, p)
				for a, ar := range rd.Aspects {
					if ar != nil {
						aspSum[a] += om.Weight * float64(ar.Score+2) * 1.25
						aspW[a] += om.Weight
					}
				}
			}
			or.Mentions = append(or.Mentions, om)
		}
		for _, a := range aspectNames {
			if aspW[a] > 0 {
				v := round3(aspSum[a] / aspW[a])
				or.Aspects[a] = &v
			} else {
				or.Aspects[a] = nil
			}
		}
		sort.SliceStable(or.Mentions, func(i, j int) bool { return or.Mentions[i].Weight > or.Mentions[j].Weight })
		rests = append(rests, or)
	}
	cityMean, ok := score.WeightedMean(cityPts)
	if !ok {
		cityMean = 2.5
	}
	rng := rand.New(rand.NewPCG(20261210, 1))
	scored := 0
	for i := range rests {
		rests[i].Result = score.Score(pts[rests[i].Name], cityMean, rng)
		if rests[i].Result.Score != nil {
			scored++
		}
	}
	sort.SliceStable(rests, func(i, j int) bool {
		a, b := rests[i].Result.Score, rests[j].Result.Score
		switch {
		case a == nil && b == nil:
			return rests[i].Result.NEff > rests[j].Result.NEff
		case a == nil:
			return false
		case b == nil:
			return true
		}
		return *a > *b
	})

	// 5. Export.
	total, dups := 0, 0
	for _, m := range all {
		total++
		if m.duplicate {
			dups++
		}
	}
	fetched := 0
	for _, ps := range cp.Listing {
		fetched += len(ps)
	}
	out := map[string]any{
		"generated_at": now, "model": cfg.LLM.ClaudeModel, "prompt_sha256": promptSHA,
		"city_mean": round3(cityMean), "k": score.K, "half_life_months": 12,
		"sources": listedSources(cp),
		"counts": map[string]any{"posts_fetched": fetched, "mentions": total, "duplicates": dups, "read": len(readings),
			"restaurants_scored": scored, "promotional": stats["promotional"], "dropped_no_alias": stats["no_alias_in_text"],
			"injection_suspected": stats["injection_suspected"]},
		"restaurants": rests,
	}
	dest := filepath.Join(root, "apps", "web", "public-data", "restaurants.json")
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if err := writeJSON(dest, out); err != nil {
		return err
	}
	fmt.Printf("posts fetched %d, mentions %d (duplicates %d), read %d, restaurants scored %d/%d, city mean %.2f, spent this run $%.4f\n",
		fetched, total, dups, len(readings), scored, len(rests), cityMean, spent)
	fmt.Println("wrote", dest)
	return nil
}

// mentionRating is the mean of the aspect scores (else the overall score),
// mapped from -2..+2 to 0..5.
func mentionRating(rd reading) (float64, bool) {
	var sum float64
	n := 0
	for _, a := range rd.Aspects {
		if a != nil {
			sum += float64(a.Score)
			n++
		}
	}
	switch {
	case n > 0:
		return round3((sum/float64(n) + 2) * 1.25), true
	case rd.Overall != nil:
		return round3((float64(*rd.Overall) + 2) * 1.25), true
	}
	return 0, false
}

func snippet(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func slugify(s string) string {
	return strings.Trim(slugRe.ReplaceAllString(strings.ToLower(s), "-"), "-")
}

func clamp01(v float64) float64 { return math.Max(0, math.Min(1, v)) }

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// listedSources describes what was read: subreddit and date range.
func listedSources(cp cachedPosts) []string {
	var out []string
	for _, sub := range []string{"bangalorefoodies", "BangaloreFood"} {
		ps := cp.Listing[sub]
		if len(ps) == 0 {
			continue
		}
		out = append(out, fmt.Sprintf("r/%s (%d posts, %s to %s)", sub, len(ps),
			ps[len(ps)-1].Created.Format("2006-01-02"), ps[0].Created.Format("2006-01-02")))
	}
	return out
}
