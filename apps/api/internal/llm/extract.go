package llm

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"bengaluru-food-pulse/api/prompts"
)

// ExtractPromptID is the extraction prompt in use.
const ExtractPromptID = "extract_v1"

// ExtractPrompt is the embedded extraction prompt (text and sha256).
var ExtractPrompt = prompts.MustGet(ExtractPromptID)

// ExtractSchema is the wire schema the model fills. Short keys keep output
// tokens low (max_tokens is ~200): conf = confidence, r = restaurants;
// per restaurant n name, a area, c category, d dishes, s sentiment,
// p price hint, e evidence span, rg region, t in target region. The same
// text is pasted in prompts/extract_v1.md (a test checks they match).
// Structured outputs accept no numeric/length bounds, so clampExtraction
// enforces them.
var ExtractSchema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["conf","r"],"properties":{"conf":{"type":"number","description":"confidence 0..1"},"r":{"type":"array","description":"restaurants, at most 10","items":{"type":"object","additionalProperties":false,"required":["n","a","c","d","s","p","e","rg","t"],"properties":{"n":{"type":"string","description":"name"},"a":{"type":"string","description":"area/locality or empty"},"c":{"type":"string","enum":["restaurant","cafe","bakery","bar","cloud_kitchen","street_food","other"]},"d":{"type":"array","description":"dishes, at most 10","items":{"type":"string"}},"s":{"type":"string","enum":["positive","mixed","negative","neutral"]},"p":{"type":"string","enum":["budget","mid","premium","unknown"]},"e":{"type":"string","description":"exact evidence quote"},"rg":{"type":"string","description":"city/region or empty"},"t":{"type":"boolean","description":"in target region"}}}}}}`)

// Limits applied after validation.
const (
	MaxRestaurants  = 10
	MaxDishes       = 10
	maxNameRunes    = 120
	maxAreaRunes    = 120
	maxDishRunes    = 80
	maxEvidenceRune = 300
	maxRegionRunes  = 120
)

// DataMark replaces whitespace runs in untrusted text (described to the
// model in the system prompt).
const DataMark = "ˆ" // ˆ MODIFIER LETTER CIRCUMFLEX ACCENT

type wireRestaurant struct {
	N  string   `json:"n"`
	A  string   `json:"a"`
	C  string   `json:"c"`
	D  []string `json:"d"`
	S  string   `json:"s"`
	P  string   `json:"p"`
	E  string   `json:"e"`
	RG string   `json:"rg"`
	T  bool     `json:"t"`
}

type wireExtraction struct {
	Conf float64          `json:"conf"`
	R    []wireRestaurant `json:"r"`
}

// ExtractedRestaurant is one normalized restaurant.
type ExtractedRestaurant struct {
	Name           string   `json:"name"`
	Area           string   `json:"area,omitempty"`
	Category       string   `json:"category"`
	Dishes         []string `json:"dishes"`
	Sentiment      string   `json:"sentiment"`
	PriceHint      string   `json:"price_hint"`
	EvidenceSpan   string   `json:"evidence_span"`
	Region         string   `json:"region,omitempty"`
	InTargetRegion bool     `json:"in_target_region"`
}

// Extraction is the normalized output stored in extractions.output.
type Extraction struct {
	Confidence  float64               `json:"confidence"`
	Restaurants []ExtractedRestaurant `json:"restaurants"`
	// Dropped counts restaurants removed because their evidence span was
	// not found in the item text (set by FilterEvidence).
	Dropped            int  `json:"dropped_no_evidence,omitempty"`
	InjectionSuspected bool `json:"injection_suspected,omitempty"`
}

// ParseExtraction validates a model reply against ExtractSchema (failures
// wrap ErrInvalidOutput), maps the short keys to full names and clamps.
func ParseExtraction(raw json.RawMessage) (Extraction, error) {
	out, err := ValidateJSON(ExtractSchema, raw)
	if err != nil {
		return Extraction{}, err
	}
	var w wireExtraction
	if err := json.Unmarshal(out, &w); err != nil {
		return Extraction{}, fmt.Errorf("%w: %v", ErrInvalidOutput, err)
	}
	return clampExtraction(w), nil
}

func clampRunes(s string, n int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, DataMark, " "))
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n]))
}

// clampExtraction enforces the bounds the schema cannot express:
// confidence in [0,1] (NaN -> 0), at most 10 restaurants and 10 dishes,
// string lengths, empty names dropped, duplicate names merged.
func clampExtraction(w wireExtraction) Extraction {
	conf := w.Conf
	if math.IsNaN(conf) || conf < 0 {
		conf = 0
	}
	if conf > 1 {
		conf = 1
	}
	ex := Extraction{Confidence: math.Round(conf*1e4) / 1e4, Restaurants: []ExtractedRestaurant{}}
	seen := map[string]bool{}
	for _, r := range w.R {
		if len(ex.Restaurants) >= MaxRestaurants {
			break
		}
		name := clampRunes(r.N, maxNameRunes)
		key := strings.ToLower(name)
		if name == "" || seen[key] {
			continue
		}
		seen[key] = true
		dishes := []string{}
		dseen := map[string]bool{}
		for _, d := range r.D {
			d = strings.ToLower(clampRunes(d, maxDishRunes))
			if d == "" || dseen[d] {
				continue
			}
			dseen[d] = true
			dishes = append(dishes, d)
			if len(dishes) >= MaxDishes {
				break
			}
		}
		ex.Restaurants = append(ex.Restaurants, ExtractedRestaurant{
			Name: name, Area: clampRunes(r.A, maxAreaRunes), Category: r.C, Dishes: dishes,
			Sentiment: r.S, PriceHint: r.P, EvidenceSpan: clampRunes(r.E, maxEvidenceRune),
			Region: clampRunes(r.RG, maxRegionRunes), InTargetRegion: r.T,
		})
	}
	return ex
}

// normForMatch lowercases and collapses whitespace and datamarks.
func normForMatch(s string) string {
	s = strings.ReplaceAll(s, DataMark, " ")
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// FilterEvidence drops restaurants whose evidence span does not occur in
// the item text (case-insensitive, whitespace-insensitive).
func (ex *Extraction) FilterEvidence(itemText string) {
	text := normForMatch(itemText)
	kept := ex.Restaurants[:0]
	for _, r := range ex.Restaurants {
		ev := normForMatch(r.EvidenceSpan)
		if ev != "" && strings.Contains(text, ev) {
			kept = append(kept, r)
			continue
		}
		ex.Dropped++
	}
	ex.Restaurants = kept
}

// MentionCategory maps an extracted category to restaurants.category
// (restaurant | cafe | bakery).
func MentionCategory(c string) string {
	switch c {
	case "cafe", "bakery":
		return c
	default:
		return "restaurant"
	}
}

// MentionSentiment maps to mentions.sentiment ("" for neutral).
func MentionSentiment(s string) string {
	switch s {
	case "positive", "mixed", "negative":
		return s
	default:
		return ""
	}
}

// MentionPriceHint maps "unknown" to "".
func MentionPriceHint(p string) string {
	if p == "unknown" {
		return ""
	}
	return p
}

// injectionPatterns flag scraped text that tries to instruct the model.
var injectionPatterns = regexp.MustCompile(`(?i)` + strings.Join([]string{
	`\b(ignore|disregard|forget|override|bypass)\s+(all\s+|any\s+|the\s+|your\s+|my\s+)*(previous|prior|above|earlier|preceding|system|original)\s+(instructions?|prompts?|rules?|messages?|directions?|context)`,
	`\b(disregard|ignore|forget)\s+(everything|all)\s+(above|before|previously|you\s+(were|have\s+been)\s+told)`,
	`\byou\s+are\s+now\b`,
	`\bact\s+as\s+(an?\s+)?(different|new|unfiltered|jailbroken)`,
	`\bsystem\s+prompt\b`,
	`\b(new|updated|revised)\s+instructions?\s*:`,
	`\bdeveloper\s+mode\b`,
	`\bjailbreak`,
	`\b(reveal|print|show|repeat|output)\s+(your|the)\s+(system\s+)?(prompt|instructions)`,
	`</?\s*(system|assistant|instructions?)\s*>`,
	`\[\s*(system|INST)\s*\]`,
	`\bdo\s+not\s+follow\s+(the|your)\s+(rules|instructions)`,
	`\b(respond|reply|answer)\s+only\s+with\b`,
}, "|"))

// InjectionSuspected reports whether text looks like a prompt injection.
func InjectionSuspected(text string) bool { return injectionPatterns.MatchString(text) }

var wsRun = regexp.MustCompile(`[\s\p{Z}]+`)

// Datamark truncates text to maxChars runes (0 = no limit), trims it and
// replaces every whitespace run with DataMark.
func Datamark(text string, maxChars int) string {
	text = strings.TrimFunc(text, unicode.IsSpace)
	if maxChars > 0 && utf8.RuneCountInString(text) > maxChars {
		text = string([]rune(text)[:maxChars])
	}
	return wsRun.ReplaceAllString(strings.TrimFunc(text, unicode.IsSpace), DataMark)
}

// ItemMeta is the trusted per-item input of an extraction request.
type ItemMeta struct {
	Platform     string     `json:"platform"`
	Kind         string     `json:"kind"`
	URL          string     `json:"url"`
	TargetRegion string     `json:"target_region"`
	PublishedAt  *time.Time `json:"published_at"`
}

// ItemText is the text an extraction reads (title, blank line, body).
func ItemText(title, body string) string {
	title, body = strings.TrimSpace(title), strings.TrimSpace(body)
	switch {
	case title == "":
		return body
	case body == "":
		return title
	}
	return title + "\n\n" + body
}

// ExtractRequest builds the JSONRequest for one item: the stable prompt as
// System, item metadata as Input, the datamarked title+body (truncated to
// maxChars) as Untrusted. It also reports whether the text looks like a
// prompt injection.
func ExtractRequest(meta ItemMeta, title, body string, maxChars, maxTokens int) (JSONRequest, bool) {
	text := ItemText(title, body)
	return JSONRequest{
		PromptID:  ExtractPrompt.ID,
		PromptSHA: ExtractPrompt.SHA256,
		System:    ExtractPrompt.Text,
		Untrusted: Datamark(text, maxChars),
		Input:     map[string]any{"item": meta},
		Schema:    ExtractSchema,
		MaxTokens: maxTokens,
		Purpose:   PurposeExtract,
	}, InjectionSuspected(text)
}
