// Package pipeline turns a stored item (title, body_raw, body_format, url)
// into its processed form: parse -> readable -> sanitize -> markdown ->
// normalize -> hash. Everything here is pure Go and deterministic, so running
// it twice on the same input gives byte-identical output (the process job's
// idempotency rests on that). Near-duplicate lookup (dedup.go) is the only
// part that reads the database.
package pipeline

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"bengaluru-food-pulse/api/internal/model"
)

// Version identifies the processing rules; bump it when output changes.
const Version = "pipeline_v1"

// MaxBodyBytes caps the raw body the pipeline reads (a full HTML page can be
// megabytes of markup; the readable part is never that large).
const MaxBodyBytes = 2 << 20

// Input is one item as stored by the fetch side.
type Input struct {
	Title      string
	BodyRaw    string
	BodyFormat string // model.FormatText | FormatMarkdown | FormatHTML
	URL        string // item URL: the base for relative links

	// Links and Images the connector already stored on the row (for example
	// a Reddit link post's target or a YouTube thumbnail). They are merged
	// into the output so processing never loses them.
	Links  []string
	Images []string
}

// Output is what the process job writes back to items.
type Output struct {
	Title       string // normalized title (not written: titles are fetch-owned)
	BodyMD      string // safe markdown for display
	BodyText    string // plain text for search (items.tsv) and matching
	MatchText   string // folded words of title + body text: the lowercase copy for matching
	Links       []string
	Images      []string
	ContentHash []byte // sha256(MatchText)
	Simhash     uint64 // 0 when the text has no words (stored as NULL)
	WordCount   int    // number of words in MatchText

	// ScanText is "title\nbody_text": the string restaurant and region
	// matching run on. Tokens are its folded words with byte offsets.
	ScanText string
	Tokens   []Token
}

// HasSimhash reports whether a simhash should be stored.
func (o Output) HasSimhash() bool { return o.WordCount > 0 }

func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Run executes steps 1-4 and 6 (author hashing, step 5, happens at fetch
// time: see AuthorHash).
func Run(in Input) (Output, error) {
	var out Output
	base := ParseBase(in.URL)
	raw := truncateUTF8(in.BodyRaw, MaxBodyBytes)

	var md, text string
	var links, images []string
	switch in.BodyFormat {
	case model.FormatHTML:
		res, err := ConvertHTML(raw, base)
		if err != nil {
			return out, err
		}
		md, links, images = res.Markdown, res.Links, res.Images
		var textLinks []string
		text, textLinks = CleanURLsInText(NormalizeText(res.Text))
		links = append(links, textLinks...)
	case model.FormatMarkdown:
		md, links, images = SafeMarkdown(raw, base)
		text = NormalizeText(MarkdownToText(md))
	case model.FormatText, "":
		// Plain text is displayed as markdown too, so it goes through the
		// same neutralizer; body_text keeps the literal characters.
		md, links, images = SafeMarkdown(raw, base)
		text, _ = CleanURLsInText(NormalizeText(UnescapeEntities(raw)))
	default:
		return out, fmt.Errorf("unknown body_format %q", in.BodyFormat)
	}

	out.Title = NormalizeText(UnescapeEntities(in.Title))
	out.BodyMD = md
	out.BodyText = text
	out.Links = MergeURLs(in.Links, links)
	out.Images = MergeURLs(in.Images, images)

	out.ScanText = strings.TrimSpace(out.Title + "\n" + out.BodyText)
	out.Tokens = Tokenize(out.ScanText)
	words := TokenTexts(out.Tokens)
	out.MatchText = strings.Join(words, " ")
	out.WordCount = len(words)
	out.ContentHash = ContentHash(out.MatchText)
	out.Simhash = Simhash(words)
	return out, nil
}
