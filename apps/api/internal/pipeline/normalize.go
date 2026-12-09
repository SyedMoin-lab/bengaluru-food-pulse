package pipeline

import (
	"html"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// invisible are characters removed everywhere: zero-width space, BOM, soft
// hyphen, word joiner. ZWJ/ZWNJ are kept: they matter in Indic scripts and
// emoji sequences.
func invisible(r rune) bool {
	return r == '\u200b' || r == '\ufeff' || r == '\u00ad' || r == '\u2060'
}

// cleanControls drops control characters except newline and tab, removes
// invisible characters and turns CRLF/CR into LF.
func cleanControls(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case invisible(r), r == utf8.RuneError:
			return -1
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, s)
}

// NormalizeText is the step-4 normalizer for plain text (body_text, titles):
// NFKC, control and invisible characters removed, runs of horizontal
// whitespace collapsed to one space, every line trimmed, blank lines removed
// (paragraphs are separated by a single "\n").
func NormalizeText(s string) string {
	s = cleanControls(norm.NFKC.String(s))
	lines := strings.Split(s, "\n")
	out := lines[:0]
	for _, ln := range lines {
		ln = strings.Join(strings.FieldsFunc(ln, isHSpace), " ")
		if ln != "" {
			out = append(out, ln)
		}
	}
	return strings.Join(out, "\n")
}

func isHSpace(r rune) bool { return r != '\n' && unicode.IsSpace(r) }

// normalizeSource prepares markdown/text for body_md: NFC (lossless, unlike
// NFKC, so the displayed text keeps "½" or "™"), controls removed, trailing
// whitespace kept (two trailing spaces are a markdown hard break), and runs of
// more than one blank line collapsed.
func normalizeSource(s string) string {
	s = cleanControls(norm.NFC.String(s))
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := 0
	for _, ln := range lines {
		if strings.TrimSpace(ln) == "" {
			blank++
			if blank > 1 {
				continue
			}
			out = append(out, "")
			continue
		}
		blank = 0
		out = append(out, ln)
	}
	return strings.Trim(strings.Join(out, "\n"), "\n")
}

// UnescapeEntities decodes HTML character references. Reddit (and so Arctic
// Shift) escapes &, < and > in selftext and comment bodies, and YouTube
// returns titles with &#39; and &quot;, so every format is unescaped once.
func UnescapeEntities(s string) string {
	if !strings.Contains(s, "&") {
		return s
	}
	return html.UnescapeString(s)
}

// ---------------------------------------------------------------- tracking

var trackingExact = map[string]bool{
	"fbclid": true, "gclid": true, "dclid": true, "gbraid": true, "wbraid": true, "msclkid": true,
	"yclid": true, "twclid": true, "ttclid": true, "li_fat_id": true, "igshid": true, "igsh": true,
	"si": true, "ref": true, "ref_src": true, "ref_url": true, "ref_source": true, "referrer": true,
	"mc_cid": true, "mc_eid": true, "_ga": true, "_gl": true, "_hsenc": true, "_hsmi": true,
	"mkt_tok": true, "oly_anon_id": true, "oly_enc_id": true, "vero_id": true, "vero_conv": true,
	"rb_clickid": true, "s_cid": true, "spm": true, "share_id": true, "rdt": true, "epik": true,
	"_branch_match_id": true, "_branch_referrer": true, "trk": true, "trkcampaign": true,
	"wt_mc": true, "cmpid": true, "icid": true, "ncid": true, "sr_share": true, "scid": true,
	"pk_campaign": true, "pk_kwd": true, "pk_source": true, "pk_medium": true,
}

// youtubeTracking are share/analytics parameters YouTube adds that do not
// change what the link opens (v=, t=, list=, index= are kept).
var youtubeTracking = map[string]bool{"feature": true, "pp": true, "ab_channel": true, "embeds_referring_euri": true}

// IsTrackingParam reports whether query key k (any case) is a tracking
// parameter for host.
func IsTrackingParam(k, host string) bool {
	k = strings.ToLower(k)
	if strings.HasPrefix(k, "utm_") || trackingExact[k] {
		return true
	}
	h := strings.ToLower(host)
	if (strings.HasSuffix(h, "youtube.com") || h == "youtu.be") && youtubeTracking[k] {
		return true
	}
	return false
}

// StripTracking removes tracking query parameters from an absolute or
// relative URL, keeping the order and encoding of the other parameters, and
// lower-cases the scheme and host. Unparseable input is returned unchanged.
func StripTracking(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	if u.RawQuery != "" {
		parts := strings.Split(u.RawQuery, "&")
		kept := parts[:0]
		for _, p := range parts {
			if p == "" {
				continue
			}
			k := p
			if i := strings.IndexByte(p, '='); i >= 0 {
				k = p[:i]
			}
			if dk, err := url.QueryUnescape(k); err == nil {
				k = dk
			}
			if IsTrackingParam(k, u.Hostname()) {
				continue
			}
			kept = append(kept, p)
		}
		u.RawQuery = strings.Join(kept, "&")
	}
	u.ForceQuery = false
	return u.String()
}

// ResolveURL makes ref absolute against base (base may be nil), strips
// tracking parameters, and reports whether the result is a safe absolute
// http(s) URL (mailto is reported separately because it is a safe link but
// not a web link).
func ResolveURL(ref string, base *url.URL) (resolved string, web, mailto bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", false, false
	}
	if strings.HasPrefix(strings.ToLower(ref), "www.") {
		ref = "https://" + ref
	}
	u, err := url.Parse(ref)
	if err != nil {
		return "", false, false
	}
	switch strings.ToLower(u.Scheme) {
	case "mailto":
		return u.String(), false, true
	case "http", "https":
	case "":
		if base == nil || base.Host == "" {
			return "", false, false
		}
		u = base.ResolveReference(u)
	default:
		return "", false, false // javascript:, data:, vbscript:, file:, ...
	}
	if u.Host == "" {
		return "", false, false
	}
	return StripTracking(u.String()), true, false
}

// ParseBase parses an item URL for use as the base of relative links.
func ParseBase(raw string) *url.URL {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	return u
}

// ---------------------------------------------------------------- bare URLs

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

func isURLByte(c byte) bool {
	return c > ' ' && c != '<' && c != '>' && c != '"' && c != '`' && c != '\'' && c < 0x7f
}

// bareURLAt returns the end of a bare URL starting at s[i] ("http://",
// "https://" or "www."), or -1. Trailing punctuation and unbalanced closing
// brackets are not part of the URL.
func bareURLAt(s string, i int) int {
	if i > 0 {
		r, _ := utf8.DecodeLastRuneInString(s[:i])
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '/' || r == '.' || r == '@' {
			return -1
		}
	}
	rest := s[i:]
	var min int
	switch {
	case hasPrefixFold(rest, "https://"):
		min = len("https://") + 1
	case hasPrefixFold(rest, "http://"):
		min = len("http://") + 1
	case hasPrefixFold(rest, "www."):
		min = len("www.") + 2
	default:
		return -1
	}
	j := i
	for j < len(s) && isURLByte(s[j]) {
		j++
	}
	// Trim trailing punctuation and unbalanced closers.
	for j > i {
		c := s[j-1]
		switch c {
		case '.', ',', ';', ':', '!', '?', '*', '_', '~':
			j--
			continue
		case ')', ']', '}':
			open := map[byte]byte{')': '(', ']': '[', '}': '{'}[c]
			if strings.Count(s[i:j], string(open)) < strings.Count(s[i:j], string(c)) {
				j--
				continue
			}
		}
		break
	}
	if j-i < min {
		return -1
	}
	return j
}

// BareURLEnd returns the end of a bare URL ("http://", "https://", "www.")
// starting at s[i], or -1.
func BareURLEnd(s string, i int) int { return bareURLAt(s, i) }

// CleanURLsInText strips tracking parameters from every bare URL in s and
// returns the rewritten text with the absolute web URLs found, in order.
func CleanURLsInText(s string) (string, []string) {
	var b strings.Builder
	var links []string
	last := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != 'h' && c != 'H' && c != 'w' && c != 'W' {
			continue
		}
		end := bareURLAt(s, i)
		if end < 0 {
			continue
		}
		raw := s[i:end]
		cleaned := StripTracking(raw)
		if abs, web, _ := ResolveURL(cleaned, nil); web {
			links = append(links, abs)
		}
		b.WriteString(s[last:i])
		b.WriteString(cleaned)
		last = end
		i = end - 1
	}
	if last == 0 {
		return s, links
	}
	b.WriteString(s[last:])
	return b.String(), links
}

// IsImageURL guesses whether an absolute URL points at an image.
func IsImageURL(u string) bool {
	pu, err := url.Parse(u)
	if err != nil {
		return false
	}
	h := strings.ToLower(pu.Hostname())
	if h == "i.redd.it" || h == "preview.redd.it" || h == "i.imgur.com" || strings.HasSuffix(h, ".ytimg.com") ||
		strings.HasSuffix(h, "cdninstagram.com") {
		return true
	}
	p := strings.ToLower(pu.Path)
	for _, ext := range []string{".jpg", ".jpeg", ".png", ".gif", ".webp", ".avif"} {
		if strings.HasSuffix(p, ext) {
			return true
		}
	}
	return false
}

// MergeURLs returns the distinct URLs of the lists in order of first
// appearance, after tracking parameters are stripped. Non-web entries are
// dropped.
func MergeURLs(lists ...[]string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, l := range lists {
		for _, u := range l {
			abs, web, _ := ResolveURL(u, nil)
			if !web || seen[abs] {
				continue
			}
			seen[abs] = true
			out = append(out, abs)
		}
	}
	return out
}
