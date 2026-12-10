package pipeline

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Token is one folded word of a source string with its byte span
// [Start, End) in that source. Folding is what every matcher in the
// processing code uses (region aliases, restaurant names, the food lexicon,
// highlights), so matches are case- and accent-insensitive and the offsets
// still point into the original text.
type Token struct {
	Text  string
	Start int
	End   int
}

// specialFolds covers letters that NFKD does not decompose but Postgres
// unaccent maps (so Go and SQL folding agree on common Latin text).
var specialFolds = map[rune]string{
	'ß': "ss", 'æ': "ae", 'Æ': "ae", 'œ': "oe", 'Œ': "oe", 'ø': "o", 'Ø': "o",
	'đ': "d", 'Đ': "d", 'ł': "l", 'Ł': "l", 'ı': "i", 'þ': "th", 'Þ': "th",
}

func isApostrophe(r rune) bool { return r == '\'' || r == '’' || r == 'ʼ' || r == '‘' }

// isLatinLike reports whether diacritics on r should be dropped. Marks on
// Indic and other scripts are part of the letter and are kept.
func isLatinLike(r rune) bool {
	return r < 0x80 || unicode.In(r, unicode.Latin, unicode.Greek, unicode.Cyrillic)
}

// foldRune appends the folded form of r to dst: NFKD (compatibility
// decomposition, so "ﬁ" -> "fi" and fullwidth letters -> ASCII), Latin
// combining marks removed, lower case. prevLatin tells whether the previous
// emitted rune was Latin-like (for marks that arrive as separate runes).
func foldRune(dst []rune, r rune, prevLatin bool) ([]rune, bool) {
	if r < utf8.RuneSelf {
		if 'A' <= r && r <= 'Z' {
			r += 'a' - 'A'
		}
		return append(dst, r), true
	}
	if s, ok := specialFolds[r]; ok {
		return append(dst, []rune(s)...), true
	}
	if unicode.Is(unicode.Mn, r) {
		if prevLatin {
			return dst, prevLatin
		}
		return append(dst, r), false
	}
	d := norm.NFKD.String(string(r))
	latin := prevLatin
	base := true
	for _, x := range d {
		if unicode.Is(unicode.Mn, x) {
			if latin {
				continue
			}
			dst = append(dst, x)
			continue
		}
		if base {
			latin = isLatinLike(x)
			base = false
		}
		dst = append(dst, unicode.ToLower(x))
	}
	return dst, latin
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.M, r)
}

// Tokenize splits s into folded words. A word is a run of letters, digits
// and combining marks; everything else separates words. A possessive "'s"
// at the end of a word is dropped ("Bangalore's" -> "bangalore",
// "Meghana's" -> "meghana"); other apostrophes inside a word are removed and
// the word continues ("O'Brien" -> "obrien").
func Tokenize(s string) []Token {
	var toks []Token
	var cur []rune
	var folded []rune
	start, end := -1, 0
	prevLatin := false
	flush := func() {
		if start >= 0 && len(cur) > 0 {
			toks = append(toks, Token{Text: string(cur), Start: start, End: end})
		}
		cur = cur[:0]
		start = -1
	}
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size <= 1 {
			flush()
			i += max(size, 1)
			continue
		}
		if isApostrophe(r) && start >= 0 {
			j := i + size
			if j < len(s) && (s[j] == 's' || s[j] == 'S') && !letterAt(s, j+1) {
				flush() // possessive: end the word before the apostrophe
				i = j + 1
				continue
			}
			if letterAt(s, j) {
				i = j // inner apostrophe: drop it, keep the word going
				continue
			}
			flush()
			i = j
			continue
		}
		folded, prevLatin = foldRune(folded[:0], r, prevLatin)
		word := false
		for _, fr := range folded {
			if isWordRune(fr) {
				word = true
				break
			}
		}
		if !word {
			flush()
			prevLatin = false
			i += size
			continue
		}
		if start < 0 {
			start = i
		}
		for _, fr := range folded {
			if isWordRune(fr) {
				cur = append(cur, fr)
			}
		}
		end = i + size
		i += size
	}
	flush()
	return toks
}

func letterAt(s string, i int) bool {
	if i >= len(s) {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s[i:])
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// TokenTexts returns the folded text of each token.
func TokenTexts(toks []Token) []string {
	out := make([]string, len(toks))
	for i, t := range toks {
		out[i] = t.Text
	}
	return out
}

// Fold returns the folded words of s joined by single spaces: the
// "lowercase copy for matching" (lower-case, accent-free, NFKC-compatible,
// punctuation-free).
func Fold(s string) string { return strings.Join(TokenTexts(Tokenize(s)), " ") }
