package pipeline

import (
	"slices"
	"strings"
	"testing"

	"bengaluru-food-pulse/api/internal/model"
)

func TestRunMarkdownRedditPost(t *testing.T) {
	out, err := Run(Input{
		Title:      "Best biryani in Kormangala? &amp; why",
		BodyFormat: model.FormatMarkdown,
		URL:        "https://www.reddit.com/r/bangalore/comments/abc123/best_biryani/",
		BodyRaw: "Tried **Meghana Foods** last week &lt;script&gt;alert(1)&lt;/script&gt;\n\n" +
			"Menu: [zomato](https://www.zomato.com/bangalore/meghana?utm_source=reddit) and [wiki](/r/bangalore/wiki)\n\n" +
			"Pincode 560034\u00a0\u00a0 ok",
		Links: []string{"https://www.zomato.com/bangalore/meghana", "https://old.example.com/a?fbclid=1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertNoRawHTML(t, out.BodyMD)
	if out.Title != "Best biryani in Kormangala? & why" {
		t.Errorf("title = %q", out.Title)
	}
	wantText := "Tried Meghana Foods last week <script>alert(1)</script>\nMenu: zomato and wiki\nPincode 560034 ok"
	if out.BodyText != wantText {
		t.Errorf("body_text\n got %q\nwant %q", out.BodyText, wantText)
	}
	wantLinks := []string{
		"https://www.zomato.com/bangalore/meghana",
		"https://old.example.com/a",
		"https://www.reddit.com/r/bangalore/wiki",
	}
	if !slices.Equal(out.Links, wantLinks) {
		t.Errorf("links = %q, want %q", out.Links, wantLinks)
	}
	if !strings.HasPrefix(out.MatchText, "best biryani in kormangala why tried meghana foods") {
		t.Errorf("match text = %q", out.MatchText)
	}
	if out.WordCount != len(strings.Fields(out.MatchText)) || out.WordCount == 0 {
		t.Errorf("word count %d for %q", out.WordCount, out.MatchText)
	}
	if !out.HasSimhash() || len(out.ContentHash) != 32 {
		t.Error("hashes missing")
	}
	// Tokens point into ScanText.
	for _, tk := range out.Tokens[:5] {
		if Fold(out.ScanText[tk.Start:tk.End]) != tk.Text {
			t.Errorf("token %q does not match source %q", tk.Text, out.ScanText[tk.Start:tk.End])
		}
	}

	// Deterministic: same input, same output (the process job relies on it
	// for idempotency).
	again, _ := Run(Input{
		Title: "Best biryani in Kormangala? &amp; why", BodyFormat: model.FormatMarkdown,
		URL:     "https://www.reddit.com/r/bangalore/comments/abc123/best_biryani/",
		BodyRaw: "Tried **Meghana Foods** last week &lt;script&gt;alert(1)&lt;/script&gt;\n\n" + "Menu: [zomato](https://www.zomato.com/bangalore/meghana?utm_source=reddit) and [wiki](/r/bangalore/wiki)\n\n" + "Pincode 560034\u00a0\u00a0 ok",
		Links:   []string{"https://www.zomato.com/bangalore/meghana", "https://old.example.com/a?fbclid=1"},
	})
	if again.BodyMD != out.BodyMD || again.Simhash != out.Simhash || string(again.ContentHash) != string(out.ContentHash) {
		t.Error("Run is not deterministic")
	}
}

func TestRunTextYouTubeDescription(t *testing.T) {
	out, err := Run(Input{
		Title:      "Bengaluru&#39;s Best Dosa | Food Vlog",
		BodyFormat: model.FormatText,
		URL:        "https://www.youtube.com/watch?v=abc",
		BodyRaw:    "Full list: https://example.com/dosa?utm_medium=yt&page=2\nWatch <b>this</b> https://youtu.be/xyz?si=abc&t=10",
		Images:     []string{"https://i.ytimg.com/vi/abc/hqdefault.jpg"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.Title != "Bengaluru's Best Dosa | Food Vlog" {
		t.Errorf("title = %q", out.Title)
	}
	assertNoRawHTML(t, out.BodyMD)
	wantText := "Full list: https://example.com/dosa?page=2\nWatch <b>this</b> https://youtu.be/xyz?t=10"
	if out.BodyText != wantText {
		t.Errorf("body_text\n got %q\nwant %q", out.BodyText, wantText)
	}
	wantLinks := []string{"https://example.com/dosa?page=2", "https://youtu.be/xyz?t=10"}
	if !slices.Equal(out.Links, wantLinks) {
		t.Errorf("links = %q, want %q", out.Links, wantLinks)
	}
	if !slices.Equal(out.Images, []string{"https://i.ytimg.com/vi/abc/hqdefault.jpg"}) {
		t.Errorf("images = %q", out.Images)
	}
}

func TestRunHTML(t *testing.T) {
	out, err := Run(Input{
		Title:      "Review",
		BodyFormat: model.FormatHTML,
		URL:        "https://blog.example.com/2026/12/review.html",
		BodyRaw:    `<div><p>Great <b>ghee roast</b> at <a href="../../places/x?gclid=1">Place X</a></p><script>bad()</script><p>see https://example.com/m?ref=tw</p></div>`,
	})
	if err != nil {
		t.Fatal(err)
	}
	assertNoRawHTML(t, out.BodyMD)
	if !strings.Contains(out.BodyMD, "[Place X](https://blog.example.com/places/x)") {
		t.Errorf("body_md = %q", out.BodyMD)
	}
	if out.BodyText != "Great ghee roast at Place X\nsee https://example.com/m" {
		t.Errorf("body_text = %q", out.BodyText)
	}
	want := []string{"https://blog.example.com/places/x", "https://example.com/m"}
	if !slices.Equal(out.Links, want) {
		t.Errorf("links = %q, want %q", out.Links, want)
	}
}

func TestRunRejectsUnknownFormat(t *testing.T) {
	if _, err := Run(Input{BodyFormat: "rtf", BodyRaw: "x"}); err == nil {
		t.Fatal("unknown format accepted")
	}
}

func TestRunEmptyBody(t *testing.T) {
	out, err := Run(Input{BodyFormat: model.FormatText})
	if err != nil {
		t.Fatal(err)
	}
	if out.HasSimhash() || out.WordCount != 0 || out.BodyText != "" {
		t.Errorf("empty body produced %+v", out)
	}
}
