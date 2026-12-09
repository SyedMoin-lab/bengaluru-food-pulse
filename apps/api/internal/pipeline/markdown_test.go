package pipeline

import (
	"net/url"
	"slices"
	"strings"
	"testing"
)

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// assertNoRawHTML fails if md contains a "<" that is not backslash-escaped,
// i.e. anything a CommonMark renderer could pass through as raw HTML.
func assertNoRawHTML(t *testing.T, md string) {
	t.Helper()
	for i := 0; i < len(md); i++ {
		if md[i] == '\\' {
			i++
			continue
		}
		if md[i] == '<' {
			t.Fatalf("raw '<' at byte %d in %q", i, md)
		}
	}
}

func TestSafeMarkdownNeutralizesInjection(t *testing.T) {
	base := mustURL(t, "https://www.reddit.com/r/bangalore/comments/abc123/best_biryani/")
	cases := []struct {
		name    string
		in      string
		want    string   // exact output, if set
		has     []string // substrings that must appear
		hasNot  []string // substrings that must not appear
		links   []string // exact web links, if set
		images  []string // exact images, if set
		noLinks bool
	}{
		{name: "script tag", in: `<script>alert(1)</script>`, want: `&lt;script>alert(1)&lt;/script>`, noLinks: true},
		{name: "img onerror", in: `hi <img src=x onerror=alert(1)>`, want: `hi &lt;img src=x onerror=alert(1)>`, noLinks: true},
		{name: "entity-encoded script (Reddit escapes &, <, >)", in: `&lt;script&gt;alert(1)&lt;/script&gt;`, want: `&lt;script>alert(1)&lt;/script>`},
		{name: "double-encoded entity stays literal", in: `&amp;lt;b&amp;gt;`, want: `&amp;lt;b&amp;gt;`},
		{name: "html comment", in: `a <!-- hidden --> b`, want: `a &lt;!-- hidden --> b`},
		{name: "javascript autolink", in: `<javascript:alert(1)>`, want: `&lt;javascript:alert(1)>`},
		{name: "javascript link keeps text only", in: `[click me](javascript:alert(1))`, want: `click me`, noLinks: true},
		{name: "mixed-case javascript link", in: `[x](JaVaScRiPt:alert(1))`, want: `x`, noLinks: true},
		{name: "angle-bracket javascript link", in: `[x](<javascript:alert(1)>)`, want: `x`, noLinks: true},
		{name: "data image dropped", in: `![pixel](data:image/png;base64,AAAA)`, want: `pixel`, noLinks: true},
		{name: "vbscript link", in: `[v](vbscript:msgbox)`, want: `v`, noLinks: true},
		{name: "code span is escaped too", in: "use `<b>` tags", want: "use `&lt;b>` tags"},
		{name: "backslash escape preserved", in: `\<b> is not a tag`, want: `\<b> is not a tag`},
		{
			name:  "relative link made absolute",
			in:    `see [the wiki](/r/bangalore/wiki/food)`,
			want:  `see [the wiki](https://www.reddit.com/r/bangalore/wiki/food)`,
			links: []string{"https://www.reddit.com/r/bangalore/wiki/food"},
		},
		{
			name:  "tracking params stripped, title dropped",
			in:    `[menu](https://www.zomato.com/bangalore/meghana-foods?utm_source=reddit&id=7 "Menu")`,
			want:  `[menu](https://www.zomato.com/bangalore/meghana-foods?id=7)`,
			links: []string{"https://www.zomato.com/bangalore/meghana-foods?id=7"},
		},
		{
			name:  "http autolink becomes explicit link",
			in:    `<https://example.com/a?fbclid=xyz>`,
			want:  `[https://example.com/a](https://example.com/a)`,
			links: []string{"https://example.com/a"},
		},
		{
			name:  "bare url cleaned in place",
			in:    `check https://www.youtube.com/watch?v=abc123&t=42&si=SHARE ok`,
			want:  `check https://www.youtube.com/watch?v=abc123&t=42 ok`,
			links: []string{"https://www.youtube.com/watch?v=abc123&t=42"},
		},
		{
			name:   "image collected",
			in:     `![plate](https://i.redd.it/abc.jpg)`,
			want:   `![plate](https://i.redd.it/abc.jpg)`,
			images: []string{"https://i.redd.it/abc.jpg"},
		},
		{name: "mailto kept", in: `[mail](mailto:hi@example.com)`, want: `[mail](mailto:hi@example.com)`, noLinks: true},
		{
			name:   "reference definitions",
			in:     "[a][1] [b][2]\n\n[1]: javascript:alert(1)\n[2]: /wiki/food",
			has:    []string{"[2]: https://www.reddit.com/wiki/food"},
			hasNot: []string{"javascript"},
		},
		{
			name:   "link text with nested markup",
			in:     `[**Meghana** <b>Foods</b>](https://example.com/m)`,
			want:   `[**Meghana** &lt;b>Foods&lt;/b>](https://example.com/m)`,
			links:  []string{"https://example.com/m"},
			hasNot: []string{"<b>"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			md, links, images := SafeMarkdown(c.in, base)
			assertNoRawHTML(t, md)
			if c.want != "" && md != c.want {
				t.Errorf("SafeMarkdown(%q)\n got %q\nwant %q", c.in, md, c.want)
			}
			for _, s := range c.has {
				if !strings.Contains(md, s) {
					t.Errorf("output %q lacks %q", md, s)
				}
			}
			for _, s := range c.hasNot {
				if strings.Contains(md, s) {
					t.Errorf("output %q contains %q", md, s)
				}
			}
			if c.noLinks && len(links) != 0 {
				t.Errorf("links = %q, want none", links)
			}
			if c.links != nil && !slices.Equal(links, c.links) {
				t.Errorf("links = %q, want %q", links, c.links)
			}
			if c.images != nil && !slices.Equal(images, c.images) {
				t.Errorf("images = %q, want %q", images, c.images)
			}
		})
	}
}

func TestSafeMarkdownPathologicalInputIsBounded(t *testing.T) {
	in := strings.Repeat("[", 50000) + strings.Repeat("<", 1000)
	md, _, _ := SafeMarkdown(in, nil)
	assertNoRawHTML(t, md)
}

func TestMarkdownToTextSpoilerFromReddit(t *testing.T) {
	// Reddit sends ">!x!<" as "&gt;!x!&lt;"; SafeMarkdown keeps ">" and
	// writes "<" as "&lt;", and the spoiler markers must still vanish.
	md, _, _ := SafeMarkdown("try the &gt;!secret biryani!&lt; and > > quote", nil)
	if got, want := MarkdownToText(md), "try the secret biryani and > > quote"; got != want {
		t.Errorf("got %q, want %q (md %q)", got, want, md)
	}
	md, _, _ = SafeMarkdown("&gt;!whole line spoiler!&lt;", nil)
	if got, want := MarkdownToText(md), "whole line spoiler"; got != want {
		t.Errorf("got %q, want %q (md %q)", got, want, md)
	}
}

func TestMarkdownToText(t *testing.T) {
	md := strings.Join([]string{
		"# Best biryani #",
		"",
		"**Meghana** and _Empire_ near [Koramangala](https://example.com/k) ![plate](https://i.redd.it/a.jpg)",
		"> quoted line",
		"- item one",
		"1. first",
		"---",
		">!spoiler!< ~~old~~ snake_case `code`",
		"| a | b |",
		"|---|---|",
		"| c | d |",
		"```",
		"&lt;b> &amp;lt;",
		"```",
		"Tom &amp; Jerry",
	}, "\n")
	want := strings.Join([]string{
		"Best biryani",
		"",
		"Meghana and Empire near Koramangala plate",
		"quoted line",
		"item one",
		"first",
		"spoiler old snake_case code",
		"  a   b  ",
		"  c   d  ",
		"<b> &lt;",
		"Tom & Jerry",
	}, "\n")
	if got := MarkdownToText(md); got != want {
		t.Errorf("MarkdownToText\n got %q\nwant %q", got, want)
	}
}
