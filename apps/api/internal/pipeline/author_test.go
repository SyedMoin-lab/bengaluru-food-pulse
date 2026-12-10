package pipeline

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestAuthorHash(t *testing.T) {
	const salt = "test-salt"
	ref := func(platform, handle string) string {
		m := hmac.New(sha256.New, []byte(salt))
		m.Write([]byte(platform + ":" + handle))
		return hex.EncodeToString(m.Sum(nil))
	}
	cases := []struct {
		name, platform, handle, want string
	}{
		{"plain", "reddit", "foodie_blr", ref("reddit", "foodie_blr")},
		{"case and spaces", "reddit", "  FoodIE_BLR ", ref("reddit", "foodie_blr")},
		{"u/ prefix", "reddit", "u/foodie_blr", ref("reddit", "foodie_blr")},
		{"@ prefix", "youtube", "@MadrasEats", ref("youtube", "madraseats")},
		{"platform lower-cased", "Reddit", "foodie_blr", ref("reddit", "foodie_blr")},
		{"empty", "reddit", "", ""},
		{"blank", "reddit", "   ", ""},
		{"deleted", "reddit", "[deleted]", ""},
		{"removed", "reddit", "[Removed]", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := AuthorHash(salt, c.platform, c.handle)
			if got != c.want {
				t.Fatalf("AuthorHash(%q, %q) = %q, want %q", c.platform, c.handle, got, c.want)
			}
			if got != "" && (len(got) != 64 || strings.Contains(got, strings.ToLower(strings.TrimSpace(c.handle)))) {
				t.Fatalf("hash %q is not an opaque 64-char hex digest", got)
			}
		})
	}

	base := AuthorHash(salt, "reddit", "foodie_blr")
	if AuthorHash(salt, "youtube", "foodie_blr") == base {
		t.Error("same handle on different platforms must hash differently")
	}
	if AuthorHash("other-salt", "reddit", "foodie_blr") == base {
		t.Error("hash must depend on the salt")
	}
	if AuthorHash(salt, "reddit", "foodie_blr2") == base {
		t.Error("different handles collide")
	}
}
