package pipeline

import (
	"crypto/sha256"
	"math/bits"
)

// Simhash feature choice
//
// Features are the folded words (unigrams) plus adjacent word pairs
// (bigrams) of the token stream (lower-case, accent-free, punctuation
// removed, so formatting and case never change a feature). Every occurrence
// adds weight 1, so the weights are term frequencies. Unigrams make the hash
// tolerant of small edits, and bigrams keep some word order, so two posts that
// share a vocabulary but say different things stay apart. Word 3-shingles were
// tried first and rejected: in a seeded experiment over Zipf-distributed text,
// one changed word in a 100-word post stayed within Hamming 3 only 29% of the
// time (unigram+bigram: 81%; 200 words with 3 edits: 15% vs 77%), and neither
// variant put any unrelated pair within 3 (closest unrelated pair: 5 bits).
// Each feature is hashed with 64-bit FNV-1a followed by the splitmix64
// finalizer (FNV alone has weak avalanche on short, similar strings, which
// would correlate bits). The hash is stable across processes and versions,
// which matters because it is stored and compared across runs.

const (
	fnvOffset = 14695981039346656037
	fnvPrime  = 1099511628211
)

func fnv1a(s string) uint64 {
	h := uint64(fnvOffset)
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= fnvPrime
	}
	return h
}

func mix64(z uint64) uint64 {
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

// SimhashFeatures returns the features Simhash uses for words: every word,
// then every adjacent pair joined by a space. Repeats are kept (they are the
// term-frequency weights).
func SimhashFeatures(words []string) []string {
	if len(words) == 0 {
		return nil
	}
	out := make([]string, 0, 2*len(words)-1)
	out = append(out, words...)
	for i := 0; i+1 < len(words); i++ {
		out = append(out, words[i]+" "+words[i+1])
	}
	return out
}

// Simhash is the 64-bit simhash of folded words. It returns 0 for no words
// (callers store NULL in that case).
func Simhash(words []string) uint64 {
	feats := SimhashFeatures(words)
	if len(feats) == 0 {
		return 0
	}
	var v [64]int
	for _, f := range feats {
		h := mix64(fnv1a(f))
		for i := range 64 {
			if h&(1<<uint(i)) != 0 {
				v[i]++
			} else {
				v[i]--
			}
		}
	}
	var out uint64
	for i := range 64 {
		if v[i] > 0 {
			out |= 1 << uint(i)
		}
	}
	return out
}

// Hamming is the number of differing bits.
func Hamming(a, b uint64) int { return bits.OnesCount64(a ^ b) }

// Bands splits a simhash into the four 16-bit bands stored in
// items.sim_b0..sim_b3 (b0 = top 16 bits). By the pigeonhole principle two
// hashes within Hamming distance 3 share at least one band.
func Bands(h uint64) [4]uint16 {
	return [4]uint16{uint16(h >> 48), uint16(h >> 32), uint16(h >> 16), uint16(h)}
}

// ContentHash is sha256 of the canonical text: the folded words of title and
// body text joined by single spaces (see Output.MatchText). Case, accents,
// punctuation, whitespace and tracking parameters therefore never change it.
func ContentHash(matchText string) []byte {
	s := sha256.Sum256([]byte(matchText))
	return s[:]
}
