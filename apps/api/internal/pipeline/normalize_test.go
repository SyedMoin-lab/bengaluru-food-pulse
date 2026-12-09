package pipeline

import (
	"reflect"
	"strings"
	"testing"
)

func TestNormalizeText(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"nfkc fullwidth", "Ｂｉｒｙａｎｉ ＨＳＲ", "Biryani HSR"},
		{"nfkc ligature", "ﬁlter coffee", "filter coffee"},
		{"collapse spaces and tabs", "best   dosa\t\tin  town", "best dosa in town"},
		{"nbsp and thin space", "masala\u00a0dosa\u2009here", "masala dosa here"},
		{"trim lines, drop blank lines", "  line one  \n\n\n   line two\n", "line one\nline two"},
		{"crlf", "a\r\nb\rc", "a\nb\nc"},
		{"zero width and bom removed", "bir\u200byani\ufeff", "biryani"},
		{"soft hyphen removed", "Kora\u00admangala", "Koramangala"},
		{"controls removed", "a\x00b\x07c", "abc"},
		{"zwj kept (emoji)", "👨\u200d🍳 chef", "👨\u200d🍳 chef"},
		{"empty", "  \n\t ", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := NormalizeText(c.in); got != c.want {
				t.Fatalf("NormalizeText(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestFoldLowercaseCopy(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Café Coffee Day", "cafe coffee day"},
		{"KORAMANGALA 5th Block", "koramangala 5th block"},
		{"Bangalore's best biryani!!", "bangalore best biryani"},
		{"Meghana's", "meghana"},
		{"O'Brien’s Pub", "obrien pub"},
		{"T. Nagar", "t nagar"},
		{"Crème brûlée @ Toit & Co.", "creme brulee toit co"},
		{"Straße", "strasse"},
		{"pani-puri / chaat", "pani puri chaat"},
		{"बिरयानी अच्छी है", "बिरयानी अच्छी है"}, // Indic vowel signs are part of the word
		{"Ｈｙｄ", "hyd"},
	}
	for _, c := range cases {
		if got := Fold(c.in); got != c.want {
			t.Errorf("Fold(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestTokenizeOffsetsPointIntoSource(t *testing.T) {
	src := "Went to Café Noir — Kormangala's best!"
	for _, tok := range Tokenize(src) {
		if Fold(src[tok.Start:tok.End]) != tok.Text {
			t.Errorf("token %q span %d:%d = %q", tok.Text, tok.Start, tok.End, src[tok.Start:tok.End])
		}
	}
	got := TokenTexts(Tokenize(src))
	want := []string{"went", "to", "cafe", "noir", "kormangala", "best"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tokens = %v, want %v", got, want)
	}
}

func TestStripTracking(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://example.com/p?utm_source=ig&utm_medium=social&id=7", "https://example.com/p?id=7"},
		{"https://example.com/p?fbclid=abc", "https://example.com/p"},
		{"https://example.com/?gclid=1&q=dosa&_ga=2.1", "https://example.com/?q=dosa"},
		{"https://www.instagram.com/p/Cx1/?igshid=MzRl&igsh=ZTk", "https://www.instagram.com/p/Cx1/"},
		{"https://youtu.be/abc123?si=XyZ&t=42", "https://youtu.be/abc123?t=42"},
		{"https://www.youtube.com/watch?v=abc&feature=shared&pp=ygU&t=10s", "https://www.youtube.com/watch?v=abc&t=10s"},
		{"https://example.com/x?ref=hn&ref_src=twsrc&mc_cid=1&mc_eid=2", "https://example.com/x"},
		{"https://example.com/x?UTM_Campaign=Big&b=2&a=1", "https://example.com/x?b=2&a=1"}, // order kept
		{"https://Example.COM/Path?keep=1#frag", "https://example.com/Path?keep=1#frag"},
		{"https://www.reddit.com/r/bangalore/comments/x/y/?share_id=abc&context=3", "https://www.reddit.com/r/bangalore/comments/x/y/?context=3"},
		{"https://example.com/feature?feature=x", "https://example.com/feature?feature=x"}, // feature= only for YouTube
		{"https://example.com/plain", "https://example.com/plain"},
	}
	for _, c := range cases {
		if got := StripTracking(c.in); got != c.want {
			t.Errorf("StripTracking(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

func TestCleanURLsInText(t *testing.T) {
	in := "Menu: https://zomato.com/meghana?utm_source=x. Also (www.example.com/a?fbclid=1) and http://x.co"
	text, links := CleanURLsInText(in)
	want := "Menu: https://zomato.com/meghana. Also (www.example.com/a) and http://x.co"
	if text != want {
		t.Fatalf("text = %q\nwant %q", text, want)
	}
	wantLinks := []string{"https://zomato.com/meghana", "https://www.example.com/a", "http://x.co"}
	if !reflect.DeepEqual(links, wantLinks) {
		t.Fatalf("links = %v, want %v", links, wantLinks)
	}
}

func TestResolveURL(t *testing.T) {
	base := ParseBase("https://www.reddit.com/r/bangalore/comments/abc/best_biryani/")
	cases := []struct {
		ref         string
		want        string
		web, mailto bool
	}{
		{"/r/bangalorefoodies", "https://www.reddit.com/r/bangalorefoodies", true, false},
		{"details?utm_source=x", "https://www.reddit.com/r/bangalore/comments/abc/best_biryani/details", true, false},
		{"//i.redd.it/x.jpg", "https://i.redd.it/x.jpg", true, false},
		{"javascript:alert(1)", "", false, false},
		{"JavaScript:alert(1)", "", false, false},
		{"data:text/html;base64,PHNjcmlwdD4=", "", false, false},
		{"vbscript:msgbox", "", false, false},
		{"mailto:food@example.com", "mailto:food@example.com", false, true},
	}
	for _, c := range cases {
		got, web, mailto := ResolveURL(c.ref, base)
		if got != c.want || web != c.web || mailto != c.mailto {
			t.Errorf("ResolveURL(%q) = %q,%v,%v want %q,%v,%v", c.ref, got, web, mailto, c.want, c.web, c.mailto)
		}
	}
	if _, web, _ := ResolveURL("/relative", nil); web {
		t.Error("relative URL without a base must not resolve")
	}
}

func TestMergeURLsDedupesAndCleans(t *testing.T) {
	got := MergeURLs([]string{"https://a.com/x?utm_source=1", "javascript:x"}, []string{"https://a.com/x", "https://b.com"})
	want := []string{"https://a.com/x", "https://b.com"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if strings.Join(MergeURLs(nil), "") != "" {
		t.Fatal("empty merge")
	}
}
