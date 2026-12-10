package pipeline

import (
	"net/url"
	"regexp"
	"strings"
)

// Markdown safety model
//
// body_md must be safe to render with any CommonMark renderer, even one that
// passes raw HTML through. Every raw-HTML construct in CommonMark (HTML
// blocks, inline tags, comments, declarations, autolinks with odd schemes)
// starts with "<", so SafeMarkdown writes every "<" that is not already
// backslash-escaped as the entity "&lt;". It does this everywhere, including
// inside code spans and fenced blocks: deciding "this is code" differently
// from the renderer is how sanitizers get bypassed, and the only cost is
// that "&lt;" shows literally inside the rare code block. Link and image
// destinations are rewritten to absolute http(s) URLs without tracking
// parameters (mailto is allowed for links); any other scheme (javascript:,
// data:, vbscript:, file:) drops the link and keeps its text. http(s)
// autolinks become explicit [url](url) links.

type urlCollector struct {
	base   *url.URL
	links  []string
	images []string
}

func (c *urlCollector) addWeb(u string, image bool) {
	if image || IsImageURL(u) {
		c.images = append(c.images, u)
	}
	if !image {
		c.links = append(c.links, u)
	}
}

// SafeMarkdown turns user markdown (Reddit selftext and comments) into safe
// markdown with absolute, tracking-free links. It returns the markdown and
// the web links and images it references, in order of appearance.
func SafeMarkdown(md string, base *url.URL) (string, []string, []string) {
	c := &urlCollector{base: base}
	src := normalizeSource(UnescapeEntities(md))
	src = c.rewriteRefDefs(src)
	return c.inline(src), c.links, c.images
}

var refDefRe = regexp.MustCompile(`^( {0,3}\[[^\]\n]+\]:[ \t]*)(<[^>\n]*>|\S+)(.*)$`)

// rewriteRefDefs rewrites reference-style link definitions ("[1]: /path")
// and drops the ones with an unsafe destination.
func (c *urlCollector) rewriteRefDefs(s string) string {
	if !strings.Contains(s, "]:") {
		return s
	}
	lines := strings.Split(s, "\n")
	out := lines[:0]
	for _, ln := range lines {
		m := refDefRe.FindStringSubmatch(ln)
		if m == nil {
			out = append(out, ln)
			continue
		}
		dest := strings.TrimSuffix(strings.TrimPrefix(m[2], "<"), ">")
		abs, web, mailto := ResolveURL(unescapeBackslashes(dest), c.base)
		if !web && !mailto {
			continue
		}
		out = append(out, m[1]+escapeDest(abs))
	}
	return strings.Join(out, "\n")
}

func isASCIIPunct(c byte) bool {
	return (c >= '!' && c <= '/') || (c >= ':' && c <= '@') || (c >= '[' && c <= '`') || (c >= '{' && c <= '~')
}

var entityRe = regexp.MustCompile(`^&(?:#[0-9]{1,7}|#[xX][0-9a-fA-F]{1,6}|[A-Za-z][A-Za-z0-9]{1,31});`)

// inline rewrites one block of markdown text (see the safety model above).
func (c *urlCollector) inline(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 16)
	for i := 0; i < len(s); {
		ch := s[i]
		switch {
		case ch == '\\':
			if i+1 < len(s) && isASCIIPunct(s[i+1]) {
				b.WriteString(s[i : i+2])
				i += 2
				continue
			}
			b.WriteByte(ch)
			i++
		case ch == '!' && i+1 < len(s) && s[i+1] == '[':
			if l, ok := parseLink(s, i+1); ok {
				c.emitLink(&b, l, true)
				i = l.end
				continue
			}
			b.WriteByte('!')
			i++
		case ch == '[':
			if l, ok := parseLink(s, i); ok {
				c.emitLink(&b, l, false)
				i = l.end
				continue
			}
			b.WriteByte('[')
			i++
		case ch == '<':
			if end, inner := autolinkAt(s, i); end > 0 {
				abs, web, mailto := ResolveURL(inner, nil)
				if web || mailto {
					if web {
						c.addWeb(abs, false)
					}
					b.WriteString("[" + escapeLinkText(abs) + "](" + escapeDest(abs) + ")")
					i = end
					continue
				}
			}
			b.WriteString("&lt;")
			i++
		case ch == '&':
			if entityRe.MatchString(s[i:]) {
				b.WriteString("&amp;")
			} else {
				b.WriteByte('&')
			}
			i++
		case ch == 'h' || ch == 'H' || ch == 'w' || ch == 'W':
			if end := bareURLAt(s, i); end > 0 {
				cleaned := StripTracking(s[i:end])
				if abs, web, _ := ResolveURL(cleaned, nil); web {
					c.addWeb(abs, false)
				}
				b.WriteString(cleaned)
				i = end
				continue
			}
			b.WriteByte(ch)
			i++
		default:
			b.WriteByte(ch)
			i++
		}
	}
	return b.String()
}

func (c *urlCollector) emitLink(b *strings.Builder, l mdLink, image bool) {
	text := c.inline(l.text)
	abs, web, mailto := ResolveURL(unescapeBackslashes(l.dest), c.base)
	if !web && !(mailto && !image) {
		b.WriteString(text) // unsafe, relative without a base, or unparseable
		return
	}
	if image {
		b.WriteByte('!')
	}
	if web {
		c.addWeb(abs, image)
	}
	b.WriteString("[" + text + "](" + escapeDest(abs) + ")")
}

// maxLinkText bounds the bracket scan so pathological input ("[[[[...")
// stays linear.
const maxLinkText = 4096

type mdLink struct {
	text string
	dest string
	end  int // index after the closing ")"
}

func skipSpaces(s string, k int) int {
	nl := false
	for k < len(s) {
		switch s[k] {
		case ' ', '\t':
			k++
		case '\n':
			if nl {
				return k
			}
			nl = true
			k++
		default:
			return k
		}
	}
	return k
}

// parseLink parses an inline link starting at s[i] == '[':
// [text](dest "title"). Reference links ([text][ref]) are left as text.
func parseLink(s string, i int) (mdLink, bool) {
	depth := 0
	j := i
	closed := false
	for ; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				closed = true
			}
		case '\n':
			if j+1 < len(s) && s[j+1] == '\n' {
				return mdLink{}, false
			}
		}
		if closed {
			break
		}
	}
	if !closed || j+1 >= len(s) || s[j+1] != '(' {
		return mdLink{}, false
	}
	text := s[i+1 : j]
	k := skipSpaces(s, j+2)
	var dest string
	if k < len(s) && s[k] == '<' {
		e := strings.IndexAny(s[k+1:], ">\n")
		if e < 0 || s[k+1+e] != '>' {
			return mdLink{}, false
		}
		dest = s[k+1 : k+1+e]
		k += e + 2
	} else {
		start, pd := k, 0
		for k < len(s) {
			c := s[k]
			if c == '\\' && k+1 < len(s) {
				k += 2
				continue
			}
			if c == '(' {
				pd++
			} else if c == ')' {
				if pd == 0 {
					break
				}
				pd--
			} else if c <= ' ' {
				break
			}
			k++
		}
		dest = s[start:k]
	}
	k = skipSpaces(s, k)
	if k < len(s) && (s[k] == '"' || s[k] == '\'' || s[k] == '(') {
		closer := s[k]
		if closer == '(' {
			closer = ')'
		}
		e := strings.IndexByte(s[k+1:], closer)
		if e < 0 {
			return mdLink{}, false
		}
		k = skipSpaces(s, k+e+2) // titles are dropped
	}
	if k >= len(s) || s[k] != ')' {
		return mdLink{}, false
	}
	return mdLink{text: text, dest: dest, end: k + 1}, true
}

// autolinkAt matches <scheme:...> at s[i] and returns the index after ">" and
// the inner URL, or -1.
func autolinkAt(s string, i int) (int, string) {
	e := strings.IndexAny(s[i+1:], "> \t\n<")
	if e < 0 || s[i+1+e] != '>' {
		return -1, ""
	}
	inner := s[i+1 : i+1+e]
	if !hasPrefixFold(inner, "http://") && !hasPrefixFold(inner, "https://") && !hasPrefixFold(inner, "mailto:") {
		return -1, ""
	}
	return i + e + 2, inner
}

func unescapeBackslashes(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && isASCIIPunct(s[i+1]) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

var destEscaper = strings.NewReplacer(" ", "%20", "(", "%28", ")", "%29", "<", "%3C", ">", "%3E", "\n", "%0A", "\t", "%09")

func escapeDest(u string) string { return destEscaper.Replace(u) }

var linkTextEscaper = strings.NewReplacer(`\`, `\\`, "[", `\[`, "]", `\]`, "*", `\*`, "_", `\_`, "`", "\\`")

func escapeLinkText(s string) string { return linkTextEscaper.Replace(s) }

// EscapeRawHTML writes every "<" that is not already backslash-escaped as
// "&lt;". It is applied to html-to-markdown output as defense in depth.
func EscapeRawHTML(md string) string {
	if !strings.Contains(md, "<") {
		return md
	}
	var b strings.Builder
	for i := 0; i < len(md); i++ {
		c := md[i]
		if c == '\\' && i+1 < len(md) {
			b.WriteByte(c)
			b.WriteByte(md[i+1])
			i++
			continue
		}
		if c == '<' {
			b.WriteString("&lt;")
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// ---------------------------------------------------------------- to text

var (
	fenceRe    = regexp.MustCompile("^(`{3,}|~{3,})")
	hrRe       = regexp.MustCompile(`^([-*_])(\s*[-*_]){2,}$`)
	tableSepRe = regexp.MustCompile(`^\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?$`)
	headingRe  = regexp.MustCompile(`^#{1,6}\s+`)
	listRe     = regexp.MustCompile(`^([-*+]|\d{1,9}[.)])\s+(\[[ xX]\]\s+)?`)
	setextRe   = regexp.MustCompile(`^(=+|-+)$`)
)

// MarkdownToText renders safe markdown (SafeMarkdown output) as plain text
// for search and matching: link text instead of links, image alt text,
// emphasis, heading, quote and list markers removed, entities decoded.
func MarkdownToText(md string) string {
	lines := strings.Split(md, "\n")
	out := make([]string, 0, len(lines))
	fence := ""
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if m := fenceRe.FindString(t); m != "" {
			switch {
			case fence == "":
				fence = m
				continue
			case strings.HasPrefix(m, fence[:1]) && len(m) >= len(fence):
				fence = ""
				continue
			}
		}
		if fence != "" {
			out = append(out, ln) // decoded once, below
			continue
		}
		if hrRe.MatchString(t) || tableSepRe.MatchString(t) || setextRe.MatchString(t) {
			continue
		}
		t = headingRe.ReplaceAllString(t, "")
		t = stripQuoteMarkers(t)
		t = listRe.ReplaceAllString(t, "")
		t = strings.TrimSuffix(strings.TrimSpace(t), " #")
		out = append(out, inlineToText(t))
	}
	return UnescapeEntities(strings.Join(out, "\n"))
}

// stripQuoteMarkers removes leading blockquote markers, but not the ">!" that
// opens a Reddit spoiler.
func stripQuoteMarkers(t string) string {
	for strings.HasPrefix(t, ">") && !strings.HasPrefix(t, ">!") {
		t = strings.TrimLeft(t[1:], " \t")
	}
	return t
}

func isWordByte(c byte) bool {
	return c >= 0x80 || c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func inlineToText(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && isASCIIPunct(s[i+1]):
			b.WriteByte(s[i+1])
			i += 2
		case c == '!' && i+1 < len(s) && s[i+1] == '[':
			if l, ok := parseLink(s, i+1); ok {
				b.WriteString(inlineToText(l.text))
				i = l.end
				continue
			}
			i++ // a lone "![" is noise
		case c == '[':
			if l, ok := parseLink(s, i); ok {
				b.WriteString(inlineToText(l.text))
				i = l.end
				continue
			}
			b.WriteByte(c)
			i++
		case c == '>' && i+1 < len(s) && s[i+1] == '!': // Reddit spoiler open
			i += 2
		case c == '!' && i+1 < len(s) && s[i+1] == '<': // Reddit spoiler close
			i += 2
		case c == '!' && strings.HasPrefix(s[i+1:], "&lt;"): // same, as SafeMarkdown writes it
			i += 5
		case c == '*' || c == '`' || c == '^':
			i++
		case c == '~' && i+1 < len(s) && s[i+1] == '~':
			i += 2
		case c == '_':
			// Emphasis underscores sit at a word edge; snake_case keeps its "_".
			prevWord := i > 0 && isWordByte(s[i-1]) && s[i-1] != '_'
			j := i
			for j < len(s) && s[j] == '_' {
				j++
			}
			nextWord := j < len(s) && isWordByte(s[j])
			if prevWord && nextWord {
				b.WriteString(s[i:j])
			}
			i = j
		case c == '|':
			b.WriteByte(' ')
			i++
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}
