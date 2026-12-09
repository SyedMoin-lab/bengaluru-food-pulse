package connectors

import (
	"context"
	"fmt"
	"testing"
	"time"

	"bengaluru-food-pulse/api/internal/model"
)

var t0 = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

// feed returns a newest-first feed of n entries one hour apart, starting at t0.
func feed(n int) []Entry {
	out := make([]Entry, n)
	for i := range out {
		out[i] = Entry{ID: fmt.Sprintf("v%03d", i), At: t0.Add(-time.Duration(i) * time.Hour)}
	}
	return out
}

// drive pages through f in pages of size, starting at the pager's token.
func drive(t *testing.T, p *DescPager, f []Entry, size int) []string {
	t.Helper()
	var kept []string
	tok := p.StartToken()
	for {
		start := 0
		if tok != "" {
			fmt.Sscanf(tok, "p%d", &start)
		}
		end := min(len(f), start+size)
		next := ""
		if end < len(f) {
			next = fmt.Sprintf("p%d", end)
		}
		page := f[start:end]
		keep, cont, err := p.Page(context.Background(), tok, page, next)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range keep {
			kept = append(kept, page[i].ID)
		}
		if !cont {
			return kept
		}
		tok = next
	}
}

func TestDescPagerStopsAtWatermarkMinusOverlap(t *testing.T) {
	wm := t0.Add(-5 * time.Hour) // v005
	c := model.Cursor{TargetID: 1, WatermarkTS: &wm, WatermarkID: "v005"}
	p := NewDescPager(c, Budget{MaxPages: 10, MaxItems: 100}, PagerConfig{Overlap: time.Hour, Now: t0})
	if !p.Floor().Equal(t0.Add(-6 * time.Hour)) {
		t.Fatalf("floor = %v", p.Floor())
	}
	kept := drive(t, p, feed(30), 4)
	// Keeps v000..v005 (newer than floor = v006's time), stops on page 2.
	if len(kept) != 6 || kept[0] != "v000" || kept[5] != "v005" {
		t.Fatalf("kept %v", kept)
	}
	if p.Pages() != 2 || !p.Done() {
		t.Fatalf("pages=%d done=%v", p.Pages(), p.Done())
	}
	n := p.Next()
	if n.NextPageToken != "" || !n.WatermarkTS.Equal(t0) || n.WatermarkID != "v000" {
		t.Fatalf("next cursor %+v", n)
	}
}

func TestDescPagerBudgetLeavesSweepThenResumes(t *testing.T) {
	wm := t0.Add(-20 * time.Hour)
	c := model.Cursor{TargetID: 1, WatermarkTS: &wm, WatermarkID: "v020"}
	f := feed(40)
	p := NewDescPager(c, Budget{MaxPages: 2, MaxItems: 100}, PagerConfig{Overlap: 0, Now: t0})
	kept := drive(t, p, f, 5)
	if len(kept) != 10 || p.Done() {
		t.Fatalf("first run kept %d done %v", len(kept), p.Done())
	}
	n := p.Next()
	if n.WatermarkTS == nil || !n.WatermarkTS.Equal(wm) {
		t.Fatalf("watermark moved while sweep pending: %+v", n)
	}
	sw, ok := DecodeSweep(n.NextPageToken)
	if !ok || sw.Token != "p10" || sw.HighID != "v000" || !sw.Floor.Equal(wm) {
		t.Fatalf("sweep %+v ok=%v", sw, ok)
	}

	// Second run resumes at p10 and reaches the watermark: no gap.
	p2 := NewDescPager(n, Budget{MaxPages: 5, MaxItems: 100}, PagerConfig{Now: t0.Add(time.Hour)})
	kept2 := drive(t, p2, f, 5)
	if len(kept2) != 10 || kept2[0] != "v010" || kept2[9] != "v019" {
		t.Fatalf("resume kept %v", kept2)
	}
	n2 := p2.Next()
	if n2.NextPageToken != "" || n2.WatermarkID != "v000" || !n2.WatermarkTS.Equal(t0) {
		t.Fatalf("after sweep %+v", n2)
	}
}

func TestDescPagerItemCutRereadsPage(t *testing.T) {
	p := NewDescPager(model.Cursor{}, Budget{MaxPages: 10, MaxItems: 7}, PagerConfig{InitialLookback: 100 * time.Hour, Now: t0})
	kept := drive(t, p, feed(50), 5)
	if len(kept) != 7 {
		t.Fatalf("kept %d", len(kept))
	}
	sw, ok := DecodeSweep(p.Next().NextPageToken)
	if !ok || sw.Token != "p5" {
		t.Fatalf("cut page should be re-read: %+v", sw)
	}
}

func TestDescPagerInitialLookback(t *testing.T) {
	p := NewDescPager(model.Cursor{}, Budget{MaxPages: 10, MaxItems: 100}, PagerConfig{InitialLookback: 3 * time.Hour, Now: t0})
	kept := drive(t, p, feed(20), 10)
	if len(kept) != 3 { // v000..v002; v003 is exactly at the floor
		t.Fatalf("kept %v", kept)
	}
}

func TestDescPagerDateFromAboveWatermarkKeepsWatermark(t *testing.T) {
	wm := t0.Add(-48 * time.Hour)
	from := t0.Add(-2 * time.Hour)
	c := model.Cursor{TargetID: 1, WatermarkTS: &wm, WatermarkID: "old"}
	p := NewDescPager(c, Budget{MaxPages: 5, MaxItems: 100, DateFrom: &from}, PagerConfig{Now: t0})
	kept := drive(t, p, feed(10), 5)
	if len(kept) != 2 {
		t.Fatalf("kept %v", kept)
	}
	if n := p.Next(); !n.WatermarkTS.Equal(wm) || n.WatermarkID != "old" {
		t.Fatalf("watermark advanced past a gap: %+v", n)
	}
}

func TestDescPagerSearchLowNewStops(t *testing.T) {
	known := func(_ context.Context, ids []string) (map[string]bool, error) {
		m := map[string]bool{}
		for _, id := range ids {
			m[id] = true // everything already stored
		}
		return m, nil
	}
	p := NewDescPager(model.Cursor{}, Budget{MaxPages: 10, MaxItems: 1000, Known: known},
		PagerConfig{InitialLookback: 1000 * time.Hour, Now: t0, Search: true, MinNewRatio: 0.10, LowPages: 2})
	drive(t, p, feed(100), 10)
	if p.Pages() != 2 || !p.Done() {
		t.Fatalf("search should stop after 2 low-new pages: pages=%d done=%v", p.Pages(), p.Done())
	}
}

func TestDescPagerSearchMaxPagesWhenNew(t *testing.T) {
	p := NewDescPager(model.Cursor{}, Budget{MaxPages: 3, MaxItems: 1000},
		PagerConfig{InitialLookback: 1000 * time.Hour, Now: t0, Search: true, MinNewRatio: 0.10, LowPages: 2})
	kept := drive(t, p, feed(100), 10)
	if p.Pages() != 3 || len(kept) != 30 || p.Done() {
		t.Fatalf("pages=%d kept=%d done=%v", p.Pages(), len(kept), p.Done())
	}
}
