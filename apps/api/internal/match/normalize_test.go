package match

import "testing"

func TestNormalizeName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Meghana Foods", "meghana"},
		{"Meghana's", "meghana"},
		{"MEGHANA  FOODS!", "meghana"},
		{"Hotel Empire", "empire"},
		{"Empire Restaurant", "empire"},
		{"Rameshwaram Cafe", "rameshwaram"},
		{"Café Coffee Day", "coffee day"},
		{"Ça Va Café", "ca va"},
		{"Bread & Butter", "bread butter"},
		{"Bread and Butter", "bread butter"},
		{"Toit Brewpub", "toit"},
		{"The Bakery", "the bakery"}, // all generic: kept as is
		{"CTR (Central Tiffin Room)", "ctr central tiffin room"},
		{"A2B - Adyar Ananda Bhavan", "a2b adyar ananda bhavan"},
		{"MTR 1924", "mtr 1924"},
		{"Brahmin&#39;s Coffee Bar", "brahmin coffee"},
		{"Truffles Pvt. Ltd.", "truffles"},
		{"  ", ""},
	}
	for _, c := range cases {
		if got := NormalizeName(c.in); got != c.want {
			t.Errorf("NormalizeName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := CleanDisplayName("  Meghana\u00a0Foods\n (Koramangala) "); got != "Meghana Foods (Koramangala)" {
		t.Errorf("CleanDisplayName = %q", got)
	}
}
