package match

import (
	"testing"
	"unicode/utf8"
)

func TestHighlightsOffsets(t *testing.T) {
	md := "Tried Café **Meghana** — loved the biryani ✨ at [Meghana Foods](https://x.example/meghana-biryani) " +
		"and https://meghana.example/biryani?x=1 too. MEGHANA's mutton biryani!"
	spans := Highlights(md,
		[]HighlightName{{RestaurantID: 7, Names: []string{"Meghana Foods", "Meghana"}}},
		[]string{"biryani", "mutton biryani"})
	want := []struct {
		kind, text string
		id         int64
	}{
		{SpanRestaurant, "Meghana", 7},
		{SpanDish, "biryani", 0},
		{SpanRestaurant, "Meghana Foods", 7},
		{SpanRestaurant, "MEGHANA", 7}, // the possessive is not part of the name
		{SpanDish, "mutton biryani", 0},
	}
	if len(spans) != len(want) {
		t.Fatalf("spans = %+v", spans)
	}
	runes := []rune(md)
	for i, s := range spans {
		if s.Kind != want[i].kind || s.Text != want[i].text || s.RestaurantID != want[i].id {
			t.Errorf("span %d = %+v, want %+v", i, s, want[i])
		}
		// Byte offsets slice the UTF-8 string, rune offsets the code points.
		if md[s.Start:s.End] != s.Text {
			t.Errorf("span %d: md[%d:%d] = %q", i, s.Start, s.End, md[s.Start:s.End])
		}
		if string(runes[s.StartRune:s.EndRune]) != s.Text {
			t.Errorf("span %d: runes[%d:%d] = %q", i, s.StartRune, s.EndRune, string(runes[s.StartRune:s.EndRune]))
		}
		if s.StartRune != utf8.RuneCountInString(md[:s.Start]) {
			t.Errorf("span %d: rune offset %d inconsistent", i, s.StartRune)
		}
	}
	// "é", "—" and "✨" are multi-byte, so byte and rune offsets differ after them.
	if spans[1].Start == spans[1].StartRune {
		t.Error("byte and rune offsets should differ after multi-byte characters")
	}
	if got := Highlights(md, nil, nil); len(got) != 0 {
		t.Errorf("no names: %+v", got)
	}
}
