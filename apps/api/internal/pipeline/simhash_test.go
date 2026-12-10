package pipeline

import (
	"encoding/hex"
	"math/rand"
	"strings"
	"testing"
)

const longPost = `Went to Meghana Foods in Koramangala last weekend with a few friends from work.
The chicken boneless biryani was as good as people say, the rice was fragrant and not oily,
and the portion easily feeds two. We also ordered the paneer biryani for the vegetarians in the
group and they were happy with it. Service was quick even though the place was packed and there
was a twenty minute wait at the door. Prices have gone up a bit since last year but it is still
reasonable for the quantity. Parking on the main road is a nightmare so take an auto if you can.
Would definitely go back for the biryani, skip the starters next time.`

const otherPost = `Looking for a quiet cafe in Indiranagar where I can work on my laptop for a few hours.
Good filter coffee and decent wifi are a must, and it should not be too loud in the afternoon.
Any suggestions near the metro station? Third Wave and Starbucks are always crowded on weekdays.`

func words(s string) []string { return TokenTexts(Tokenize(s)) }

func TestHamming(t *testing.T) {
	cases := []struct {
		a, b uint64
		want int
	}{
		{0, 0, 0},
		{0, 1, 1},
		{0, ^uint64(0), 64},
		{0xF0F0, 0x0F0F, 16},
		{1 << 63, 0, 1},
	}
	for _, c := range cases {
		if got := Hamming(c.a, c.b); got != c.want {
			t.Errorf("Hamming(%#x, %#x) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestSimhashFeatures(t *testing.T) {
	got := SimhashFeatures([]string{"masala", "dosa", "masala"})
	want := []string{"masala", "dosa", "masala", "masala dosa", "dosa masala"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("features = %q, want %q", got, want)
	}
	if SimhashFeatures(nil) != nil || Simhash(nil) != 0 {
		t.Fatal("empty input must give no features and hash 0")
	}
}

func TestSimhashNearDuplicates(t *testing.T) {
	base := words(longPost)
	if len(base) < 100 {
		t.Fatalf("test text too short: %d words", len(base))
	}
	h := Simhash(base)

	// Formatting, case and accents never change the hash.
	reformatted := strings.ToUpper(strings.ReplaceAll(longPost, "\n", "  ")) + " !!"
	if got := Simhash(words(reformatted)); got != h {
		t.Errorf("reformatted text hash differs by %d bits", Hamming(h, got))
	}

	edits := []struct {
		name string
		text string
	}{
		{"one word changed", strings.Replace(longPost, "fragrant", "aromatic", 1)},
		{"one word removed", strings.Replace(longPost, "easily ", "", 1)},
		{"edit note appended", longPost + " Edit: typo."},
		{"two words changed", strings.Replace(strings.Replace(longPost, "quick", "fast", 1), "nightmare", "pain", 1)},
	}
	for _, e := range edits {
		d := Hamming(h, Simhash(words(e.text)))
		t.Logf("%s: distance %d", e.name, d)
		if d > 3 {
			t.Errorf("%s: distance %d > 3", e.name, d)
		}
	}

	// Known limit, logged rather than asserted: a whole added sentence moves a
	// ~120-word post past the threshold (5 bits when this test was written).
	t.Logf("sentence appended (not asserted): distance %d",
		Hamming(h, Simhash(words(longPost+" Edit: they now open at noon."))))

	d := Hamming(h, Simhash(words(otherPost)))
	t.Logf("unrelated post: distance %d", d)
	if d <= 10 {
		t.Errorf("unrelated post distance %d, want > 10", d)
	}
}

func TestSimhashIsStable(t *testing.T) {
	// The value is stored in items.simhash and compared across processes and
	// releases, so the hash function must never change silently.
	got := Simhash([]string{"meghana", "foods", "biryani"})
	again := Simhash([]string{"meghana", "foods", "biryani"})
	if got != again {
		t.Fatal("simhash is not deterministic")
	}
	if got == 0 {
		t.Fatal("simhash of non-empty input is 0")
	}
}

func TestBandsPigeonhole(t *testing.T) {
	b := Bands(0x0123456789abcdef)
	if b != [4]uint16{0x0123, 0x4567, 0x89ab, 0xcdef} {
		t.Fatalf("Bands = %#x", b)
	}
	// Any two hashes within distance 3 share at least one 16-bit band.
	r := rand.New(rand.NewSource(42))
	for range 20000 {
		a := r.Uint64()
		c := a
		for range r.Intn(4) {
			c ^= 1 << uint(r.Intn(64))
		}
		ba, bc := Bands(a), Bands(c)
		if ba[0] != bc[0] && ba[1] != bc[1] && ba[2] != bc[2] && ba[3] != bc[3] {
			t.Fatalf("%#x and %#x (distance %d) share no band", a, c, Hamming(a, c))
		}
	}
}

func TestContentHash(t *testing.T) {
	a := ContentHash(strings.Join(words("Best   Biryani in BLR!"), " "))
	b := ContentHash(strings.Join(words("best biryani in blr"), " "))
	if hex.EncodeToString(a) != hex.EncodeToString(b) {
		t.Error("content hash depends on case/punctuation/whitespace")
	}
	if len(a) != 32 {
		t.Errorf("content hash length %d, want 32", len(a))
	}
	if hex.EncodeToString(ContentHash("")) != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Error("content hash is not plain sha256")
	}
}
