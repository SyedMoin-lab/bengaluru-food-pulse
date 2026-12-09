package connectors

import (
	"context"
	"encoding/json"
	"time"

	"bengaluru-food-pulse/api/internal/model"
)

// Sweep is the resume state of a newest-first feed that a budget stopped
// before it reached the watermark. It is stored as JSON in
// source_cursors.next_page_token. While a sweep is pending the watermark does
// not move, so nothing between the watermark and the oldest fetched item is
// ever skipped; when the sweep reaches the watermark, the watermark jumps to
// the newest item the sweep saw.
type Sweep struct {
	Token  string    `json:"tok"`             // page token to continue from ("" = newest)
	High   time.Time `json:"high"`            // newest publish time seen in this sweep
	HighID string    `json:"high_id"`         // its external id
	Floor  time.Time `json:"floor"`           // stop threshold the sweep started with
	Pages  int       `json:"pages,omitempty"` // pages fetched so far in this sweep
}

// DecodeSweep parses a cursor's next_page_token; ok is false when empty or not a sweep.
func DecodeSweep(s string) (Sweep, bool) {
	if s == "" {
		return Sweep{}, false
	}
	var sw Sweep
	if err := json.Unmarshal([]byte(s), &sw); err != nil || sw.Floor.IsZero() {
		return Sweep{}, false
	}
	return sw, true
}

// Encode serializes the sweep.
func (s Sweep) Encode() string {
	b, _ := json.Marshal(s)
	return string(b)
}

// Entry is one item of a feed page, in feed order.
type Entry struct {
	ID string
	At time.Time
}

// DescPager drives a newest-first feed (YouTube uploads playlist, YouTube
// search ordered by date, Instagram media):
//   - chronological feeds stop at the watermark minus the overlap;
//   - search feeds (Search=true) stop after LowPages pages with fewer than
//     MinNewRatio new items;
//   - both stop at MaxPages / MaxItems, leaving a Sweep to resume from.
type DescPager struct {
	cursor  model.Cursor
	budget  Budget
	search  bool
	ratio   float64
	lowMax  int
	floor   time.Time
	sweep   Sweep
	resumed bool
	advance bool // false when the run starts above the watermark (date_from newer)

	pages, items, low int
	seen              map[string]bool
	high              time.Time
	highID            string
	done              bool
	stopped           bool
	resumeToken       string
}

// PagerConfig configures a DescPager.
type PagerConfig struct {
	Overlap         time.Duration
	InitialLookback time.Duration
	Now             time.Time
	Search          bool    // apply the under-MinNewRatio rule
	MinNewRatio     float64 // 0.10
	LowPages        int     // 2
}

// NewDescPager computes the floor: a pending sweep's floor, else DateFrom
// (when older than the watermark), else watermark - overlap, else
// now - initial lookback.
func NewDescPager(c model.Cursor, b Budget, pc PagerConfig) *DescPager {
	b = b.Normalized()
	p := &DescPager{cursor: c, budget: b, search: pc.Search, ratio: pc.MinNewRatio, lowMax: pc.LowPages,
		seen: map[string]bool{}, advance: true}
	if p.lowMax <= 0 {
		p.lowMax = 2
	}
	if sw, ok := DecodeSweep(c.NextPageToken); ok {
		p.sweep, p.resumed, p.floor = sw, true, sw.Floor
		if b.DateFrom != nil && b.DateFrom.Before(sw.Floor) {
			// A backfill reaching further back than the pending sweep: start a
			// fresh sweep down to DateFrom instead.
			p.sweep, p.resumed, p.floor = Sweep{}, false, *b.DateFrom
		}
		return p
	}
	var wm *time.Time
	if c.WatermarkTS != nil {
		t := c.WatermarkTS.Add(-pc.Overlap)
		wm = &t
	}
	switch {
	case b.DateFrom != nil && (wm == nil || !b.DateFrom.After(*wm)):
		p.floor = *b.DateFrom
	case b.DateFrom != nil:
		// The run only wants items newer than DateFrom, which is above the
		// watermark: fetch them but keep the watermark where it is.
		p.floor, p.advance = *b.DateFrom, false
	case wm != nil:
		p.floor = *wm
	default:
		p.floor = pc.Now.Add(-pc.InitialLookback)
	}
	return p
}

// Floor is the publish time at or below which a chronological feed stops.
func (p *DescPager) Floor() time.Time { return p.floor }

// StartToken is the page token to request first ("" = newest page).
func (p *DescPager) StartToken() string { return p.sweep.Token }

// PageSize caps a page request so one page never exceeds the item budget.
func (p *DescPager) PageSize(platformMax int) int { return max(1, min(platformMax, p.budget.MaxItems)) }

// Pages returns the number of pages processed.
func (p *DescPager) Pages() int { return p.pages }

// Done reports whether the feed was caught up (watermark or end reached).
func (p *DescPager) Done() bool { return p.done }

// Page processes one page fetched with token `token`, whose next page is
// `next` ("" when last). It returns the indices of entries to keep and
// whether to request the next page.
func (p *DescPager) Page(ctx context.Context, token string, entries []Entry, next string) ([]int, bool, error) {
	p.pages++
	var keep []int
	reachedFloor, cut := false, false
	for i, e := range entries {
		if !e.At.IsZero() && !e.At.After(p.floor) {
			if !p.search {
				reachedFloor = true
				break
			}
			continue
		}
		if p.seen[e.ID] {
			continue
		}
		if p.items >= p.budget.MaxItems {
			cut = true
			break
		}
		p.seen[e.ID] = true
		keep = append(keep, i)
		p.items++
		if e.At.After(p.high) {
			p.high, p.highID = e.At, e.ID
		}
	}

	if p.search && len(entries) > 0 {
		newCount := len(keep)
		if p.budget.Known != nil && len(keep) > 0 {
			ids := make([]string, len(keep))
			for j, i := range keep {
				ids[j] = entries[i].ID
			}
			known, err := p.budget.Known(ctx, ids)
			if err != nil {
				return nil, false, err
			}
			newCount = 0
			for _, id := range ids {
				if !known[id] {
					newCount++
				}
			}
		}
		if float64(newCount) < p.ratio*float64(len(entries)) {
			p.low++
		}
		if p.low >= p.lowMax {
			p.done = true
		}
	}
	switch {
	case reachedFloor || next == "":
		p.done = true
	case cut:
		p.stopped, p.resumeToken = true, token // re-read this page next time
	case p.pages >= p.budget.MaxPages || p.items >= p.budget.MaxItems:
		if !p.done {
			p.stopped, p.resumeToken = true, next
		}
	}
	if p.done {
		p.stopped = false
	}
	return keep, !p.done && !p.stopped, nil
}

// Next returns the cursor to persist after a successful fetch.
func (p *DescPager) Next() model.Cursor {
	n := model.Cursor{TargetID: p.cursor.TargetID, WatermarkTS: p.cursor.WatermarkTS, WatermarkID: p.cursor.WatermarkID}
	high, highID := p.high, p.highID
	if p.resumed && p.sweep.High.After(high) {
		high, highID = p.sweep.High, p.sweep.HighID
	}
	if !p.advance {
		n.NextPageToken = p.cursor.NextPageToken
		return n
	}
	if p.stopped {
		sw := Sweep{Token: p.resumeToken, High: high, HighID: highID, Floor: p.floor, Pages: p.sweep.Pages + p.pages}
		n.NextPageToken = sw.Encode()
		return n
	}
	// Caught up: the watermark becomes the newest item seen (never moves back;
	// SaveCursor also keeps the later one).
	if !high.IsZero() && (n.WatermarkTS == nil || high.After(*n.WatermarkTS)) {
		h := high
		n.WatermarkTS, n.WatermarkID = &h, highID
	}
	n.NextPageToken = ""
	return n
}

// DropToken forgets a pending sweep's page token (for example when the
// platform rejects an expired token) and restarts from the newest page while
// keeping the sweep's floor and high mark.
func (p *DescPager) DropToken() { p.sweep.Token = "" }
