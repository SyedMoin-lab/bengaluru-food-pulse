package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"bengaluru-food-pulse/api/internal/config"
	"bengaluru-food-pulse/api/internal/connectors"
	"bengaluru-food-pulse/api/internal/connectors/arcticshift"
	"bengaluru-food-pulse/api/internal/match"
	"bengaluru-food-pulse/api/internal/model"
	"bengaluru-food-pulse/api/internal/ratelimit"
)

// probeSubreddits are the Bengaluru food subreddits; r/BangaloreFood is
// added when Arctic Shift has it.
var probeSubreddits = []string{"bangalore", "bangalorefoodies"}

const probeLookback = 3 * 365 * 24 * time.Hour

// ProbeRow is one count: how many posts in a subreddit and date window
// match a restaurant's aliases. Query ORs the quoted aliases, so the count is
// distinct posts, not a sum over aliases. Ambiguous rows use only the aliases
// that need context (Empire, Toit...) and are an upper bound. Count is nil
// when Arctic Shift could not answer.
type ProbeRow struct {
	Restaurant string `json:"restaurant"`
	Ambiguous  bool   `json:"ambiguous"`
	Query      string `json:"query"`
	Subreddit  string `json:"subreddit"`
	After      string `json:"after"`
	Before     string `json:"before"`
	Count      *int   `json:"count"`
	Error      string `json:"error,omitempty"`
}

// ProbeFile is data/alias_probe.json.
type ProbeFile struct {
	CheckedAt  time.Time         `json:"checked_at"`
	After      string            `json:"after"`
	Note       string            `json:"note"`
	Subreddits map[string]bool   `json:"subreddits"` // name -> archived by Arctic Shift
	Rows       []ProbeRow        `json:"rows"`
	Totals     []ProbeRestaurant `json:"totals"`
}

// ProbeRestaurant sums a restaurant's posts over subreddits and windows.
type ProbeRestaurant struct {
	Restaurant string `json:"restaurant"`
	Distinct   int    `json:"distinct"`
	Ambiguous  int    `json:"ambiguous"`
	Unanswered int    `json:"unanswered"`
}

const probeNote = "Post counts (title and selftext) from the Arctic Shift aggregate endpoint. " +
	"Comment text search times out on windows longer than about a month, so comments are not counted here. " +
	"r/bangalore is asked in one-year windows (longer windows time out)."

// probeWindow is one date range; busy subreddits are split into years.
type probeWindow struct{ after, before time.Time }

func probeWindows(sub string, after, now time.Time) []probeWindow {
	if !strings.EqualFold(sub, "bangalore") {
		return []probeWindow{{after, time.Time{}}}
	}
	var out []probeWindow
	for from := after; from.Before(now); from = from.AddDate(1, 0, 0) {
		to := from.AddDate(1, 0, 0)
		if to.After(now) {
			to = time.Time{}
		}
		out = append(out, probeWindow{from, to})
	}
	return out
}

// probeAliases counts Arctic Shift posts that mention each restaurant in the
// Bengaluru subreddits and writes data/alias_probe.json. It is resumable:
// rows already answered in the file are not asked again.
func probeAliases(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, log *slog.Logger) error {
	out := filepath.Join("..", "..", "data", "alias_probe.json")
	if len(os.Args) > 2 {
		out = os.Args[2]
	}
	if err := seed(ctx, pool, log); err != nil {
		return err
	}
	cat, err := match.ParseCatalogue()
	if err != nil {
		return err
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

	f := ProbeFile{Subreddits: map[string]bool{}}
	if b, err := os.ReadFile(out); err == nil {
		_ = json.Unmarshal(b, &f)
	}
	if f.Subreddits == nil {
		f.Subreddits = map[string]bool{}
	}
	now := time.Now().UTC()
	after := now.Add(-probeLookback).Truncate(24 * time.Hour)
	if f.After != "" {
		if t, err := time.Parse("2006-01-02", f.After); err == nil {
			after = t // keep the windows of a resumed run
		}
	}
	f.After = after.Format("2006-01-02")
	f.Note = probeNote
	rowKey := func(r ProbeRow) string {
		return fmt.Sprintf("%s|%t|%s|%s|%s", r.Restaurant, r.Ambiguous, r.Subreddit, r.After, r.Before)
	}
	done := map[string]bool{}
	for _, r := range f.Rows {
		if r.Count != nil {
			done[rowKey(r)] = true
		}
	}
	save := func() error {
		f.CheckedAt = time.Now().UTC()
		f.Totals = probeTotals(f.Rows)
		b, err := json.MarshalIndent(f, "", "  ")
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		return os.WriteFile(out, append(b, '\n'), 0o644)
	}

	subs := append([]string{}, probeSubreddits...)
	if _, ok := f.Subreddits["BangaloreFood"]; !ok {
		exists, err := as.SubredditExists(ctx, "BangaloreFood")
		if err != nil {
			return fmt.Errorf("check r/BangaloreFood: %w", err)
		}
		f.Subreddits["BangaloreFood"] = exists
	}
	if f.Subreddits["BangaloreFood"] {
		subs = append(subs, "BangaloreFood")
	}
	for _, s := range probeSubreddits {
		f.Subreddits[s] = true
	}
	log.Info("probe subreddits", "subreddits", subs, "r/BangaloreFood archived", f.Subreddits["BangaloreFood"])

	for _, r := range cat {
		clear, vague := probeQueries(r)
		for _, q := range []struct {
			query     string
			ambiguous bool
		}{{clear, false}, {vague, true}} {
			if q.query == "" {
				continue
			}
			for _, sub := range subs {
				for _, w := range probeWindows(sub, after, now) {
					row := ProbeRow{Restaurant: r.Name, Ambiguous: q.ambiguous, Query: q.query, Subreddit: sub,
						After: w.after.Format("2006-01-02")}
					if !w.before.IsZero() {
						row.Before = w.before.Format("2006-01-02")
					}
					if done[rowKey(row)] {
						continue
					}
					n, err := as.Count(ctx, "posts", sub, q.query, w.after, w.before)
					switch {
					case err == nil:
						row.Count = &n
					case ctx.Err() != nil:
						return save()
					default:
						row.Error = err.Error()
						log.Warn("probe failed", "restaurant", r.Name, "subreddit", sub, "after", row.After, "err", err)
					}
					f.Rows = replaceRow(f.Rows, row, rowKey)
					if err := save(); err != nil {
						return err
					}
					log.Info("probe", "restaurant", r.Name, "ambiguous", q.ambiguous, "subreddit", sub,
						"after", row.After, "before", row.Before, "count", row.Count, "error", row.Error)
				}
			}
		}
	}
	if err := save(); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "restaurant\tdistinct posts\tambiguous (upper bound)\tunanswered")
	for _, t := range f.Totals {
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\n", t.Restaurant, t.Distinct, t.Ambiguous, t.Unanswered)
	}
	return tw.Flush()
}

// probeQueries ORs a restaurant's Latin-script aliases as quoted phrases:
// one query for aliases that cannot mean anything else, one for those that
// need context.
func probeQueries(r match.SeedRestaurant) (clear, vague string) {
	var c, v []string
	seen := map[string]bool{}
	for _, a := range r.Aliases {
		if a.Script != "" && a.Script != "latin" {
			continue
		}
		k := strings.ToLower(a.Alias)
		if seen[k] {
			continue
		}
		seen[k] = true
		phrase := `"` + strings.ReplaceAll(a.Alias, `"`, "") + `"`
		if a.NeedsContext {
			v = append(v, phrase)
		} else {
			c = append(c, phrase)
		}
	}
	return strings.Join(c, " OR "), strings.Join(v, " OR ")
}

func replaceRow(rows []ProbeRow, row ProbeRow, key func(ProbeRow) string) []ProbeRow {
	k := key(row)
	for i, r := range rows {
		if key(r) == k {
			rows[i] = row
			return rows
		}
	}
	return append(rows, row)
}

func probeTotals(rows []ProbeRow) []ProbeRestaurant {
	by := map[string]*ProbeRestaurant{}
	var order []string
	for _, r := range rows {
		t, ok := by[r.Restaurant]
		if !ok {
			t = &ProbeRestaurant{Restaurant: r.Restaurant}
			by[r.Restaurant] = t
			order = append(order, r.Restaurant)
		}
		switch {
		case r.Count == nil:
			t.Unanswered++
		case r.Ambiguous:
			t.Ambiguous += *r.Count
		default:
			t.Distinct += *r.Count
		}
	}
	out := make([]ProbeRestaurant, 0, len(order))
	for _, name := range order {
		out = append(out, *by[name])
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Distinct > out[j].Distinct })
	return out
}
