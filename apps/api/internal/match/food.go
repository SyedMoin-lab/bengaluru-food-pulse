package match

import (
	"math"
	"sort"
	"strings"

	"bengaluru-food-pulse/api/internal/pipeline"
)

// Food lexicon (rules_v1). Weights: a dish, a cuisine, a kind of eatery, a
// food app or an explicit "where to eat" phrase is a strong signal (1.0);
// meal words and recommendation words are weak (0.4) and only count
// together. FoodScore = min(1, sum of distinct term weights / 2); an item is
// food-related when the sum reaches 1.0 (score >= 0.5).
const (
	TermDish    = "dish"
	TermCuisine = "cuisine"
	TermVenue   = "venue"
	TermIntent  = "intent"

	strongWeight = 1.0
	weakWeight   = 0.4

	// FoodRelatedAt is the score at which an item counts as food-related.
	FoodRelatedAt = 0.5
)

var dishTerms = []string{
	"biryani", "biriyani", "briyani", "dum biryani", "pulao", "dosa", "dosai", "masala dosa", "set dosa",
	"neer dosa", "benne dosa", "idli", "idly", "vada", "medu vada", "sambar", "rasam", "uttapam", "pongal",
	"upma", "kesari bath", "khara bath", "bisi bele bath", "ragi mudde", "akki roti", "appam", "puttu",
	"parotta", "porotta", "kothu parotta", "paratha", "chapati", "roti", "naan", "kulcha", "thali", "meals",
	"chaat", "pani puri", "panipuri", "golgappa", "bhel puri", "sev puri", "pav bhaji", "vada pav",
	"samosa", "kachori", "jalebi", "gulab jamun", "rasmalai", "mysore pak", "halwa", "payasam", "kheer",
	"kulfi", "falooda", "lassi", "filter coffee", "chai", "masala chai", "momos", "momo", "thukpa",
	"kebab", "kabab", "kebabs", "tikka", "tandoori", "butter chicken", "chicken 65", "paneer", "dal makhani",
	"chole bhature", "rajma chawal", "haleem", "nihari", "shawarma", "falafel", "pizza", "burger",
	"burgers", "pasta", "sushi", "ramen", "dim sum", "dimsum", "noodles", "fried rice", "manchurian",
	"gobi manchurian", "sandwich", "tacos", "burrito", "nachos", "steak", "ribs", "wings",
	"croissant", "waffle", "waffles", "pancakes", "dessert", "desserts", "cake", "cakes", "pastry",
	"pastries", "brownie", "cheesecake", "donut", "donuts", "ice cream", "gelato", "mutton", "fish curry",
	"fish fry", "prawns", "prawn", "crab", "ghee roast", "kori rotti", "neer dose", "mutton biryani",
	"chicken biryani", "egg curry", "buns", "puffs", "bun maska", "irani chai", "khichdi",
}

// cuisineTerms are unambiguous cuisine names; regional adjectives and
// country names ("kerala", "chinese") are only weak signals because they
// appear in plenty of non-food posts.
var cuisineTerms = []string{
	"south indian", "north indian", "indo chinese", "pan asian", "street food", "seafood", "mughlai",
	"chettinad", "continental", "mediterranean",
}

var weakCuisineTerms = []string{
	"andhra", "hyderabadi", "kerala", "malabar", "mangalorean", "udupi", "punjabi", "bengali", "gujarati",
	"rajasthani", "konkani", "coorg", "kodava", "chinese", "italian", "korean", "japanese", "thai",
	"mexican", "lebanese", "arabian", "vegan", "mandi", "wrap",
}

var venueTerms = []string{
	"restaurant", "restaurants", "cafe", "cafes", "café", "eatery", "eateries", "bakery", "bakeries",
	"brewery", "breweries", "microbrewery", "pub", "pubs", "bistro", "dhaba", "darshini",
	"food court", "buffet", "canteen", "food truck", "tiffin", "tiffin room", "swiggy", "zomato",
	"eazydiner", "dineout", "food joint", "food spot", "food spots", "places to eat", "place to eat",
	"where to eat", "must try", "fine dining", "brunch spot", "dessert place",
}

var intentTerms = []string{
	"food", "foodie", "foodies", "eat", "eating", "ate", "dinner", "lunch", "breakfast", "brunch",
	"snacks", "recommend", "recommendation", "recommendations", "suggest", "suggestions", "tasty",
	"delicious", "yummy", "menu", "cuisine", "dish", "dishes", "spicy", "veg", "non veg", "cost for two",
	"price for two", "hungry", "craving", "takeaway", "delivery", "dine in", "bar", "mess", "rooftop",
}

type foodTerm struct {
	term   string
	kind   string
	weight float64
}

var foodIndex = func() *pipeline.PhraseIndex[foodTerm] {
	p := pipeline.NewPhraseIndex[foodTerm]()
	add := func(terms []string, kind string, w float64) {
		for _, t := range terms {
			p.Add(t, foodTerm{term: pipeline.Fold(t), kind: kind, weight: w})
		}
	}
	add(dishTerms, TermDish, strongWeight)
	add(cuisineTerms, TermCuisine, strongWeight)
	add(venueTerms, TermVenue, strongWeight)
	add(weakCuisineTerms, TermCuisine, weakWeight)
	add(intentTerms, TermIntent, weakWeight)
	return p
}()

// foodWords are folded words that appear in the lexicon; restaurant matching
// ignores phrases made only of them ("biryani" is not a restaurant).
var foodWords = func() map[string]bool {
	m := map[string]bool{}
	for _, l := range [][]string{dishTerms, cuisineTerms, weakCuisineTerms, venueTerms, intentTerms} {
		for _, t := range l {
			for _, w := range pipeline.TokenTexts(pipeline.Tokenize(t)) {
				m[w] = true
			}
		}
	}
	return m
}()

// IsFoodWord reports whether a folded word is part of the food lexicon.
func IsFoodWord(w string) bool { return foodWords[w] }

// DishHit is a dish term found in text.
type DishHit struct {
	Dish        string // folded lexicon term
	First, Last int    // token range
	Start, End  int    // byte range
}

// FoodResult is the rule-based food signal of an item.
type FoodResult struct {
	Score   float64   `json:"score"`
	Related bool      `json:"related"`
	Terms   []string  `json:"terms"`
	Dishes  []DishHit `json:"-"`
}

// ScoreFood scores folded tokens (title + body text) with the food lexicon.
func ScoreFood(toks []pipeline.Token) FoodResult {
	var r FoodResult
	seen := map[string]bool{}
	sum := 0.0
	for _, m := range foodIndex.FindAll(toks) {
		ft := m.Values[0]
		if ft.kind == TermDish {
			r.Dishes = append(r.Dishes, DishHit{Dish: ft.term, First: m.First, Last: m.Last, Start: m.Start, End: m.End})
		}
		if seen[ft.term] {
			continue
		}
		seen[ft.term] = true
		sum += ft.weight
		r.Terms = append(r.Terms, ft.term)
	}
	sort.Strings(r.Terms)
	if r.Terms == nil {
		r.Terms = []string{}
	}
	r.Score = math.Round(math.Min(1, sum/2)*1e4) / 1e4
	r.Related = r.Score >= FoodRelatedAt
	return r
}

// MinEnrichWords: shorter texts are not sent to the LLM even when they
// mention food ("biryani?" has nothing to extract).
const MinEnrichWords = 3

// EnrichReason decides the LLM hand-off: an item is ambiguous when it is
// food-related but no rule-based (alias/trigram) match reached approve_at.
// It returns "" when the item should not be enriched. Duplicates are not
// enriched (their original is).
func EnrichReason(f FoodResult, bestRuleConfidence, approveAt float64, wordCount int, duplicate bool) string {
	switch {
	case duplicate || !f.Related || wordCount < MinEnrichWords:
		return ""
	case bestRuleConfidence >= approveAt:
		return ""
	case bestRuleConfidence > 0:
		return "food_related;rule_match_below_approve;terms=" + strings.Join(firstN(f.Terms, 5), ",")
	default:
		return "food_related;no_rule_match;terms=" + strings.Join(firstN(f.Terms, 5), ",")
	}
}

func firstN(s []string, n int) []string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
