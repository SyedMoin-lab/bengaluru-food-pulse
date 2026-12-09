package jobs

import (
	"strings"
	"testing"

	"bengaluru-food-pulse/api/internal/pipeline"
)

func TestScrubAuthors(t *testing.T) {
	ig := `{"business_discovery":{"media":{"data":[{"id":"1","username":"foodie_blr","caption":"hi","like_count":3}]}}}`
	out := string(scrubAuthors([]byte(ig), "salt", "instagram"))
	if strings.Contains(out, "foodie_blr") {
		t.Fatalf("raw username kept: %s", out)
	}
	if !strings.Contains(out, pipeline.AuthorHash("salt", "instagram", "foodie_blr")) || !strings.Contains(out, `"like_count":3`) {
		t.Fatalf("scrubbed body %s", out)
	}

	reddit := `{"data":[{"author":"[deleted]","body":"gone"},{"author":"bob","id":"x","score":12345678901234567890}]}`
	out = string(scrubAuthors([]byte(reddit), "salt", "reddit"))
	if strings.Contains(out, `"bob"`) || !strings.Contains(out, "[deleted]") || !strings.Contains(out, "12345678901234567890") {
		t.Fatalf("reddit scrub %s", out)
	}

	// Bodies without author fields, or not JSON, are stored unchanged.
	for _, b := range []string{`{"data":[{"id":"1"}]}`, "Query timed out", ""} {
		if got := string(scrubAuthors([]byte(b), "salt", "reddit")); got != b {
			t.Fatalf("changed %q -> %q", b, got)
		}
	}
}
