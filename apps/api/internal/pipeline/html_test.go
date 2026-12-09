package pipeline

import (
	"slices"
	"strings"
	"testing"
)

func TestConvertHTMLFragment(t *testing.T) {
	base := mustURL(t, "https://blog.example.com/food/best-biryani.html")
	in := `<p>Try <a href="/places/meghana?utm_source=x&amp;id=4">Meghana</a> and
<a href="javascript:alert(1)">this</a> <a href="mailto:hi@example.com">mail</a>.
<img src="img/plate.jpg" alt="plate"> <img src="data:image/png;base64,AAAA" alt="px">
<img src="x" onerror="alert(2)"></p>
<script>alert(3)</script><style>p{}</style>
<p onclick="alert(4)">Second &lt;b&gt;para&lt;/b&gt;</p>
<iframe src="https://evil.example/"></iframe>`
	res, err := ConvertHTML(in, base)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("markdown:\n%s", res.Markdown)
	assertNoRawHTML(t, res.Markdown)
	for _, s := range []string{
		"[Meghana](https://blog.example.com/places/meghana?id=4)",
		"![plate](https://blog.example.com/food/img/plate.jpg)",
		"[mail](mailto:hi@example.com)",
		"this",
		"Second",
	} {
		if !strings.Contains(res.Markdown, s) {
			t.Errorf("markdown lacks %q", s)
		}
	}
	for _, s := range []string{"javascript", "alert", "data:", "onerror", "onclick", "iframe", "evil.example", "p{}"} {
		if strings.Contains(res.Markdown, s) || strings.Contains(res.Text, s) {
			t.Errorf("output contains %q", s)
		}
	}
	if want := []string{"https://blog.example.com/places/meghana?id=4"}; !slices.Equal(res.Links, want) {
		t.Errorf("links = %q, want %q", res.Links, want)
	}
	// The broken "x" image resolves to an http URL relative to the base, so it
	// stays as an image; only non-web sources are removed.
	if want := []string{"https://blog.example.com/food/img/plate.jpg", "https://blog.example.com/food/x"}; !slices.Equal(res.Images, want) {
		t.Errorf("images = %q, want %q", res.Images, want)
	}
	if res.Readable {
		t.Error("a fragment must not go through readability")
	}
	if !strings.Contains(res.Text, "Second <b>para</b>") {
		t.Errorf("text %q lacks the decoded paragraph", res.Text)
	}
}

func TestConvertHTMLFullPageUsesReadability(t *testing.T) {
	base := mustURL(t, "https://news.example.in/bengaluru/food/where-to-eat")
	para := func(s string) string { return "<p>" + s + " " + s + " " + s + "</p>\n" }
	page := `<!DOCTYPE html><html><head><title>Where to eat</title><script>var x = "<b>"</script></head><body>
<nav><a href="/">Home</a> <a href="/about">About us</a> <a href="/contact">Contact</a></nav>
<header><h1>Example News</h1></header>
<main><article>
<h2>Where to eat in Koramangala this week</h2>
` + para("Meghana Foods on the 80 Feet Road still serves the best boneless chicken biryani in the area, and the queue on Sunday afternoons proves it.") +
		para("For breakfast, the darshini near Sony World signal does crisp masala dosa and strong filter coffee for under a hundred rupees, with very fast service.") +
		para(`Read the <a href="../reviews/meghana?utm_campaign=x">full review</a> and see <img src="/images/dosa.jpg" alt="dosa"> before you go.`) +
		`</article></main>
<aside class="sidebar">Subscribe to our newsletter for more updates</aside>
<footer>Copyright Example News. <a href="/privacy">Privacy</a></footer>
</body></html>`
	res, err := ConvertHTML(page, base)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("readable=%v markdown:\n%s", res.Readable, res.Markdown)
	if !res.Readable {
		t.Fatal("full article page was not extracted by readability")
	}
	assertNoRawHTML(t, res.Markdown)
	for _, s := range []string{
		"Meghana Foods",
		"filter coffee",
		"[full review](https://news.example.in/bengaluru/reviews/meghana)",
		"![dosa](https://news.example.in/images/dosa.jpg)",
	} {
		if !strings.Contains(res.Markdown, s) {
			t.Errorf("markdown lacks %q", s)
		}
	}
	for _, s := range []string{"About us", "Copyright", "Privacy", "newsletter", "var x"} {
		if strings.Contains(res.Markdown, s) {
			t.Errorf("boilerplate %q survived readability", s)
		}
	}
	if !slices.Contains(res.Links, "https://news.example.in/bengaluru/reviews/meghana") {
		t.Errorf("links = %q", res.Links)
	}
}

func TestConvertHTMLShortFullPageFallsBackToBody(t *testing.T) {
	base := mustURL(t, "https://example.com/p/1")
	res, err := ConvertHTML(`<html><body><p>Short note about <a href="/x">idli</a>.</p></body></html>`, base)
	if err != nil {
		t.Fatal(err)
	}
	if res.Readable {
		t.Error("tiny page should not use readability")
	}
	if !strings.Contains(res.Markdown, "[idli](https://example.com/x)") {
		t.Errorf("markdown = %q", res.Markdown)
	}
}
