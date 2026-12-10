package pipeline

import "strings"

// PhraseIndex maps folded multi-word phrases to values and finds them in a
// token stream on word boundaries, longest match first. It backs the region
// gazetteer, the restaurant alias index and the food lexicon.
type PhraseIndex[T any] struct {
	m      map[string][]T
	firsts map[string]int // first word -> longest phrase length starting with it
}

func NewPhraseIndex[T any]() *PhraseIndex[T] {
	return &PhraseIndex[T]{m: map[string][]T{}, firsts: map[string]int{}}
}

// Add folds phrase and stores v under it. It returns the folded words, or nil
// when the phrase has no words.
func (p *PhraseIndex[T]) Add(phrase string, v T) []string {
	words := TokenTexts(Tokenize(phrase))
	p.AddWords(words, v)
	return words
}

// AddWords stores v under already-folded words.
func (p *PhraseIndex[T]) AddWords(words []string, v T) {
	if len(words) == 0 {
		return
	}
	key := strings.Join(words, " ")
	p.m[key] = append(p.m[key], v)
	if len(words) > p.firsts[words[0]] {
		p.firsts[words[0]] = len(words)
	}
}

// Lookup returns the values stored under the folded form of phrase.
func (p *PhraseIndex[T]) Lookup(phrase string) []T { return p.m[Fold(phrase)] }

// Len is the number of distinct phrases.
func (p *PhraseIndex[T]) Len() int { return len(p.m) }

// PhraseMatch is one hit: tokens [First, Last) of the input, bytes
// [Start, End) of the source string the tokens came from.
type PhraseMatch[T any] struct {
	First, Last int
	Start, End  int
	Key         string
	Values      []T
}

// FindAll scans toks left to right; at each position it tries the longest
// phrase first and, on a hit, continues after it (matches never overlap).
func (p *PhraseIndex[T]) FindAll(toks []Token) []PhraseMatch[T] {
	return p.FindAllFunc(toks, nil)
}

// FindAllFunc is FindAll with an accept filter: a rejected candidate makes
// the scan try the next shorter phrase at the same position.
func (p *PhraseIndex[T]) FindAllFunc(toks []Token, accept func(PhraseMatch[T]) bool) []PhraseMatch[T] {
	var out []PhraseMatch[T]
	words := make([]string, 0, 8)
	for i := 0; i < len(toks); {
		maxN := p.firsts[toks[i].Text]
		if maxN == 0 {
			i++
			continue
		}
		if maxN > len(toks)-i {
			maxN = len(toks) - i
		}
		matched := false
		for n := maxN; n >= 1; n-- {
			words = words[:0]
			for _, t := range toks[i : i+n] {
				words = append(words, t.Text)
			}
			key := strings.Join(words, " ")
			vals, ok := p.m[key]
			if !ok {
				continue
			}
			m := PhraseMatch[T]{First: i, Last: i + n, Start: toks[i].Start, End: toks[i+n-1].End, Key: key, Values: vals}
			if accept != nil && !accept(m) {
				continue
			}
			out = append(out, m)
			i += n
			matched = true
			break
		}
		if !matched {
			i++
		}
	}
	return out
}
