package geo

import (
	"regexp"
	"strings"
)

// pinRe matches a 6-digit Indian PIN (first digit 1-9), optionally written
// "560 034", on ASCII word boundaries (so 10-digit phone numbers and longer
// digit runs never match).
var pinRe = regexp.MustCompile(`\b([1-9][0-9]{2}) ?([0-9]{3})\b`)

// currencyBefore matches money markers right before a number ("Rs 560034",
// "₹500000", "INR 600017"): those are amounts, not PIN codes.
var currencyBefore = regexp.MustCompile(`(?i)(₹|rs\.?|inr|\$|usd|€)\s*$`)

// FindPincodes returns the distinct PIN codes in text, in order. A number
// is not a PIN when it ends in "000" (India Post never assigns a delivery
// office 000, while round amounts like 500000 are common), when it is
// preceded by a currency marker, or when it is part of a decimal number.
func FindPincodes(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range pinRe.FindAllStringSubmatchIndex(text, -1) {
		start, end := m[0], m[1]
		pin := text[m[2]:m[3]] + text[m[4]:m[5]]
		if strings.HasSuffix(pin, "000") {
			continue
		}
		before := text[max(0, start-6):start]
		if currencyBefore.MatchString(before) {
			continue
		}
		if start > 0 && (text[start-1] == '.' || text[start-1] == ',') && start > 1 && isDigit(text[start-2]) {
			continue
		}
		if end < len(text)-1 && (text[end] == '.' || text[end] == ',') && isDigit(text[end+1]) {
			continue
		}
		if !seen[pin] {
			seen[pin] = true
			out = append(out, pin)
		}
	}
	return out
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// ResolvePincode returns the region whose pincode prefix is the longest
// prefix of pin, the prefix length, and whether one was found. When two
// regions share the longest prefix the lowest id wins (deterministic).
func (g *Gazetteer) ResolvePincode(pin string) (int64, int, bool) {
	for n := min(len(pin), g.maxPin); n >= 1; n-- {
		ids := g.pins[pin[:n]]
		if len(ids) == 0 {
			continue
		}
		best := ids[0]
		for _, id := range ids[1:] {
			if id < best {
				best = id
			}
		}
		return best, n, true
	}
	return 0, 0, false
}
