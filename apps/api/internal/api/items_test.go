package api

import (
	"net/http"
	"net/url"
	"testing"

	"food-pulse/api/internal/match"
)

type fixture struct {
	bengaluru, koramangala      int64
	a, b, c, dup, deleted       int64
	r1, r2                      int64
	run                         int64
	snapJSON, snapText, snapBin int64
}

func seedContent(e *env) fixture {
	var f fixture
	f.bengaluru = e.id(`SELECT id FROM regions WHERE name = 'Bengaluru'`)
	f.koramangala = e.id(`SELECT id FROM regions WHERE name = 'Koramangala'`)
	f.a = e.id(`INSERT INTO items (platform, external_id, kind, title, body_text, body_md, published_at, region_id, region_method, region_strength, food_score, food_related)
		VALUES ('reddit','t3_a','post','Best biryani in Koramangala','Meghana Foods biryani is great',
		        'Café trip: **Meghana Foods** biryani is great', '2026-12-01T10:00:00Z', $1, 'gazetteer', 0.9, 0.8, true) RETURNING id`, f.koramangala)
	f.b = e.id(`INSERT INTO items (platform, external_id, kind, title, body_text, published_at, region_id)
		VALUES ('youtube','vid_b','video','Dosa tour','Masala dosa crawl', '2026-12-02T10:00:00Z', $1) RETURNING id`, f.bengaluru)
	f.c = e.id(`INSERT INTO items (platform, external_id, kind, title, body_text) VALUES ('reddit','t3_c','post','biryani again','more biryani') RETURNING id`)
	f.dup = e.id(`INSERT INTO items (platform, external_id, kind, title, published_at, duplicate_of) VALUES ('reddit','t3_d','post','dup','2026-12-03T00:00:00Z', $1) RETURNING id`, f.a)
	f.deleted = e.id(`INSERT INTO items (platform, external_id, kind, title, published_at, deleted_at) VALUES ('reddit','t3_e','post','gone','2026-12-04T00:00:00Z', now()) RETURNING id`)

	f.r1 = e.id(`INSERT INTO restaurants (name, name_norm, region_id, aliases) VALUES ('Meghana Foods', $1, $2, '{Meghana}') RETURNING id`, match.NormalizeName("Meghana Foods"), f.bengaluru)
	f.r2 = e.id(`INSERT INTO restaurants (name, name_norm, region_id) VALUES ('Meghanas Biryani', $1, $2) RETURNING id`, match.NormalizeName("Meghanas Biryani"), f.bengaluru)
	e.exec(`INSERT INTO mentions (restaurant_id, item_id, confidence, method, review_status) VALUES
		($1, $3, 0.9, 'alias', 'approved'), ($1, $4, 0.5, 'trigram', 'review'),
		($2, $4, 0.7, 'ollama', 'review'), ($2, $5, 0.4, 'trigram', 'review')`, f.r1, f.r2, f.a, f.b, f.c)
	e.exec(`INSERT INTO extractions (item_id, method, model, prompt_id, prompt_sha256, output, confidence)
		VALUES ($1, 'ollama', 'qwen3:8b', 'extract_v1', 'abc123', '{"restaurants":[]}', 0.6)`, f.a)

	f.run = e.id(`INSERT INTO crawl_runs (trigger, status) VALUES ('manual', 'succeeded') RETURNING id`)
	f.snapJSON = e.id(`INSERT INTO snapshots (sha256, url, mime, raw, http_status) VALUES (sha256('{"x":1}'::bytea), 'https://arctic-shift.photon-reddit.com/x', 'application/json', '{"x":1}'::bytea, 200) RETURNING id`)
	f.snapText = e.id(`INSERT INTO snapshots (sha256, mime, raw) VALUES (sha256('hello'::bytea), 'text/plain', 'hello'::bytea) RETURNING id`)
	f.snapBin = e.id(`INSERT INTO snapshots (sha256, mime, raw) VALUES (sha256('\xff00'::bytea), 'application/octet-stream', '\xff00'::bytea) RETURNING id`)
	e.exec(`INSERT INTO item_sources (item_id, source_url, discovered_via, query, run_id, first_seen_at, last_seen_at)
		VALUES ($1, 'https://example/listing2', 'manual', NULL, NULL, '2026-12-02T00:00:00Z', '2026-12-02T00:00:00Z')`, f.a)
	e.exec(`INSERT INTO item_sources (item_id, source_url, discovered_via, query, run_id, snapshot_id, first_seen_at, last_seen_at, seen_count)
		VALUES ($1, 'https://example/listing1', 'reddit_listing', 'biryani', $2, $3, '2026-12-01T00:00:00Z', '2026-12-05T00:00:00Z', 3)`, f.a, f.run, f.snapJSON)
	return f
}

type itemsPage struct {
	Items []struct {
		ID            int64    `json:"id"`
		RegionName    *string  `json:"region_name"`
		MaxConfidence *float64 `json:"max_confidence"`
	} `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

func ids(p itemsPage) []int64 {
	var out []int64
	for _, it := range p.Items {
		out = append(out, it.ID)
	}
	return out
}

func eq(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestListItemsFiltersAndCursor(t *testing.T) {
	e := newEnv(t, true)
	f := seedContent(e)
	var p itemsPage
	if st := e.do("GET", "/api/items", nil, &p); st != http.StatusOK || !eq(ids(p), []int64{f.b, f.a, f.c}) || p.NextCursor != nil {
		t.Fatalf("all items %d %v", st, ids(p))
	}
	// Walk one item per page.
	var walked []int64
	path := "/api/items?limit=1"
	for i := 0; i < 5; i++ {
		var pg itemsPage
		if st := e.do("GET", path, nil, &pg); st != http.StatusOK {
			t.Fatalf("page %d status %d", i, st)
		}
		walked = append(walked, ids(pg)...)
		if pg.NextCursor == nil {
			break
		}
		path = "/api/items?limit=1&cursor=" + url.QueryEscape(*pg.NextCursor)
	}
	if !eq(walked, []int64{f.b, f.a, f.c}) {
		t.Fatalf("walked %v", walked)
	}
	cases := map[string][]int64{
		"/api/items?region=" + itoa(f.bengaluru):   {f.b, f.a},
		"/api/items?region=" + itoa(f.koramangala): {f.a},
		"/api/items?q=biryani":                     {f.a, f.c}, // title weight A ranks both; ties fall back to date
		"/api/items?platform=youtube":              {f.b},
		"/api/items?min_confidence=0.8":            {f.a},
		"/api/items?include_duplicates=true":       {f.dup, f.b, f.a, f.c},
	}
	for path, want := range cases {
		var pg itemsPage
		if st := e.do("GET", path, nil, &pg); st != http.StatusOK {
			t.Fatalf("%s status %d", path, st)
		}
		got := ids(pg)
		if path == "/api/items?q=biryani" {
			if len(got) != 2 || !(contains(got, f.a) && contains(got, f.c)) {
				t.Fatalf("%s: got %v want %v", path, got, want)
			}
			continue
		}
		if !eq(got, want) {
			t.Fatalf("%s: got %v want %v", path, got, want)
		}
	}
	// Ranked search pages with the cursor too.
	var p1, p2 itemsPage
	e.do("GET", "/api/items?q=biryani&limit=1", nil, &p1)
	if p1.NextCursor == nil {
		t.Fatal("ranked page 1 has no cursor")
	}
	e.do("GET", "/api/items?q=biryani&limit=1&cursor="+url.QueryEscape(*p1.NextCursor), nil, &p2)
	if len(p2.Items) != 1 || p2.Items[0].ID == p1.Items[0].ID {
		t.Fatalf("ranked paging %v then %v", ids(p1), ids(p2))
	}
	for _, bad := range []string{"cursor=!!!", "limit=500", "min_confidence=2", "platform=tiktok", "region=-1"} {
		if st := e.do("GET", "/api/items?"+bad, nil, nil); st != http.StatusUnprocessableEntity {
			t.Fatalf("%s: status %d", bad, st)
		}
	}
}

func contains(s []int64, v int64) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func TestItemViews(t *testing.T) {
	e := newEnv(t, true)
	f := seedContent(e)
	var st struct {
		Item struct {
			Region *struct {
				Name   string `json:"name"`
				Level  string `json:"level"`
				Method string `json:"method"`
			} `json:"region"`
			Mentions []struct {
				RestaurantName string `json:"restaurant_name"`
			} `json:"mentions"`
			Extractions []struct {
				PromptID      string `json:"prompt_id"`
				PromptVersion string `json:"prompt_version"`
				Model         string `json:"model"`
			} `json:"extractions"`
			Version int `json:"version"`
		} `json:"item"`
	}
	if code := e.do("GET", "/api/items/"+itoa(f.a), nil, &st); code != http.StatusOK {
		t.Fatalf("structured %d", code)
	}
	if st.Item.Region == nil || st.Item.Region.Name != "Koramangala" || st.Item.Region.Level != "locality" || st.Item.Region.Method != "gazetteer" ||
		len(st.Item.Mentions) != 1 || st.Item.Mentions[0].RestaurantName != "Meghana Foods" ||
		len(st.Item.Extractions) != 1 || st.Item.Extractions[0].PromptVersion != "abc123" || st.Item.Version != 1 {
		t.Fatalf("structured %+v", st)
	}
	var rd struct {
		BodyMD     string       `json:"body_md"`
		Highlights []match.Span `json:"highlights"`
	}
	if code := e.do("GET", "/api/items/"+itoa(f.a)+"?view=rendered", nil, &rd); code != http.StatusOK {
		t.Fatalf("rendered %d", code)
	}
	found := false
	for _, h := range rd.Highlights {
		if h.Kind == match.SpanRestaurant && h.RestaurantID == f.r1 {
			found = true
			if rd.BodyMD[h.Start:h.End] != h.Text || h.StartRune != h.Start-1 { // "Café" has one 2-byte rune before the span
				t.Fatalf("span offsets %+v in %q", h, rd.BodyMD)
			}
		}
	}
	if !found {
		t.Fatalf("no restaurant highlight in %+v", rd)
	}
	var src struct {
		Sources []struct {
			Label      string  `json:"label"`
			SourceURL  string  `json:"source_url"`
			RunTrigger *string `json:"run_trigger"`
			SeenCount  int     `json:"seen_count"`
			FetchedAt  string  `json:"fetched_at"`
		} `json:"sources"`
	}
	if code := e.do("GET", "/api/items/"+itoa(f.a)+"?view=sources", nil, &src); code != http.StatusOK || len(src.Sources) != 2 {
		t.Fatalf("sources %d %+v", code, src)
	}
	if src.Sources[0].Label != "Source 1" || src.Sources[0].SourceURL != "https://example/listing1" || src.Sources[0].RunTrigger == nil ||
		*src.Sources[0].RunTrigger != "manual" || src.Sources[0].SeenCount != 3 || src.Sources[1].Label != "Source 2" {
		t.Fatalf("sources %+v", src)
	}
	var raw struct {
		Snapshot struct {
			ID           int64          `json:"id"`
			SHA256       string         `json:"sha256"`
			BodyEncoding string         `json:"body_encoding"`
			Body         map[string]any `json:"body"`
		} `json:"snapshot"`
	}
	if code := e.do("GET", "/api/items/"+itoa(f.a)+"?view=raw", nil, &raw); code != http.StatusOK || raw.Snapshot.ID != f.snapJSON ||
		raw.Snapshot.BodyEncoding != "json" || raw.Snapshot.Body["x"] != float64(1) || len(raw.Snapshot.SHA256) != 64 {
		t.Fatalf("raw %d %+v", code, raw)
	}
	if code := e.do("GET", "/api/items/"+itoa(f.b)+"?view=raw", nil, nil); code != http.StatusNotFound {
		t.Fatalf("raw without snapshot %d", code)
	}
	for id, enc := range map[int64]string{f.snapText: "text", f.snapBin: "base64"} {
		var s map[string]any
		if code := e.do("GET", "/api/snapshots/"+itoa(id), nil, &s); code != http.StatusOK || s["body_encoding"] != enc {
			t.Fatalf("snapshot %d: %d %+v", id, code, s)
		}
	}
	if code := e.do("GET", "/api/items/999999", nil, nil); code != http.StatusNotFound {
		t.Fatalf("missing item %d", code)
	}
	if code := e.do("GET", "/api/items/"+itoa(f.a)+"?view=nope", nil, nil); code != http.StatusUnprocessableEntity {
		t.Fatalf("bad view %d", code)
	}
}

func TestRestaurantsMentionsReview(t *testing.T) {
	e := newEnv(t, true)
	f := seedContent(e)
	var rs struct {
		Restaurants []struct {
			ID      int64    `json:"id"`
			Name    string   `json:"name"`
			Status  string   `json:"status"`
			Aliases []string `json:"aliases"`
		} `json:"restaurants"`
	}
	if st := e.do("GET", "/api/restaurants?q=meghana&region="+itoa(f.bengaluru), nil, &rs); st != http.StatusOK || len(rs.Restaurants) != 2 {
		t.Fatalf("restaurants %d %+v", st, rs)
	}
	if st := e.do("GET", "/api/restaurants?region="+itoa(f.koramangala), nil, &rs); st != http.StatusOK || len(rs.Restaurants) != 0 {
		t.Fatalf("restaurants in koramangala %d %+v", st, rs)
	}
	var one struct {
		Restaurant struct {
			Status  string   `json:"status"`
			Aliases []string `json:"aliases"`
		} `json:"restaurant"`
		MentionsMoved   int `json:"mentions_moved"`
		MentionsDropped int `json:"mentions_dropped"`
	}
	if st := e.do("PATCH", "/api/restaurants/"+itoa(f.r1), map[string]any{"action": "approve"}, &one); st != http.StatusOK || one.Restaurant.Status != "approved" {
		t.Fatalf("approve %d %+v", st, one)
	}
	if st := e.do("PATCH", "/api/restaurants/"+itoa(f.r2), map[string]any{"action": "merge", "into": f.r2}, nil); st != http.StatusUnprocessableEntity {
		t.Fatalf("self merge %d", st)
	}
	if st := e.do("PATCH", "/api/restaurants/"+itoa(f.r2), map[string]any{"action": "explode"}, nil); st != http.StatusUnprocessableEntity {
		t.Fatalf("bad action %d", st)
	}
	if st := e.do("PATCH", "/api/restaurants/"+itoa(f.r2), map[string]any{"action": "merge", "into": f.r1}, &one); st != http.StatusOK {
		t.Fatalf("merge %d", st)
	}
	// r2's mention of b (0.7) beats r1's (0.5); r2's mention of c moves.
	if one.MentionsMoved != 2 || one.MentionsDropped != 1 || !containsStr(one.Restaurant.Aliases, "Meghanas Biryani") || !containsStr(one.Restaurant.Aliases, "Meghana") {
		t.Fatalf("merge result %+v", one)
	}
	var conf float64
	var method string
	if err := e.pool.QueryRow(e.ctx, `SELECT confidence, method FROM mentions WHERE restaurant_id = $1 AND item_id = $2`, f.r1, f.b).Scan(&conf, &method); err != nil || method != "ollama" {
		t.Fatalf("kept mention %v %s %v", conf, method, err)
	}
	var merged *int64
	if err := e.pool.QueryRow(e.ctx, `SELECT merged_into FROM restaurants WHERE id = $1`, f.r2).Scan(&merged); err != nil || merged == nil || *merged != f.r1 {
		t.Fatalf("merged_into %v %v", merged, err)
	}
	if st := e.do("PATCH", "/api/restaurants/"+itoa(f.r2), map[string]any{"action": "merge", "into": f.r1}, nil); st != http.StatusConflict {
		t.Fatalf("double merge %d", st)
	}
	if st := e.do("GET", "/api/restaurants", nil, &rs); st != http.StatusOK || len(rs.Restaurants) != 1 {
		t.Fatalf("merged hidden %d %+v", st, rs)
	}

	var ms struct {
		Mentions []struct {
			ID             int64   `json:"id"`
			RestaurantName string  `json:"restaurant_name"`
			ItemTitle      *string `json:"item_title"`
			Confidence     float64 `json:"confidence"`
			ReviewStatus   string  `json:"review_status"`
		} `json:"mentions"`
	}
	if st := e.do("GET", "/api/mentions?restaurant_id="+itoa(f.r1)+"&min_confidence=0.6", nil, &ms); st != http.StatusOK || len(ms.Mentions) != 2 {
		t.Fatalf("mentions %d %+v", st, ms)
	}
	if st := e.do("GET", "/api/mentions?method=trigram", nil, &ms); st != http.StatusOK || len(ms.Mentions) != 1 {
		t.Fatalf("mentions by method %d %+v", st, ms)
	}
	if st := e.do("GET", "/api/mentions?method=gpt", nil, nil); st != http.StatusUnprocessableEntity {
		t.Fatalf("bad method %d", st)
	}
	if st := e.do("GET", "/api/review-queue", nil, &ms); st != http.StatusOK || len(ms.Mentions) != 2 {
		t.Fatalf("review queue %d %+v", st, ms)
	}
	if ms.Mentions[0].Confidence < ms.Mentions[1].Confidence || ms.Mentions[0].ReviewStatus != "review" || ms.Mentions[0].ItemTitle == nil {
		t.Fatalf("review order %+v", ms)
	}
}

func containsStr(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
