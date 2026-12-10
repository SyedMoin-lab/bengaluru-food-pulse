package jobs

import (
	"strings"
	"testing"

	"food-pulse/api/internal/pipeline"
)

func TestScrubAuthors(t *testing.T) {
	yt := `{"items":[{"snippet":{"videoId":"v1","topLevelComment":{"id":"c1","snippet":{"authorDisplayName":"@Viewer",` +
		`"authorChannelUrl":"http://www.youtube.com/@Viewer","authorChannelId":{"value":"UCviewer"},"textOriginal":"hi","likeCount":3}}}}]}`
	out := string(scrubAuthors([]byte(yt), "salt", "youtube"))
	for _, raw := range []string{"@Viewer", "UCviewer", "youtube.com/@"} {
		if strings.Contains(out, raw) {
			t.Fatalf("raw %q kept: %s", raw, out)
		}
	}
	if !strings.Contains(out, pipeline.AuthorHash("salt", "youtube", "UCviewer")) || !strings.Contains(out, `"likeCount":3`) {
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
