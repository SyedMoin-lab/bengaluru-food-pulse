package arcticshift

import (
	"regexp"
	"strings"
)

// foodTerms flag a post as food related (whole words, case-insensitive).
// Ambiguous words ("bar", "mess", "veg", "delivery") are left out on purpose.
var foodTerms = []string{
	"food", "foods", "foodie", "foodies", "restaurant", "restaurants", "eatery", "eateries", "eat", "eating",
	"cafe", "cafes", "café", "coffee", "filter coffee", "chai", "bakery", "bakeries", "dessert", "desserts",
	"biryani", "biriyani", "dosa", "dosas", "idli", "vada", "thali", "meals", "lunch", "dinner", "breakfast",
	"brunch", "buffet", "pizza", "burger", "burgers", "momos", "chaat", "kebab", "kebabs", "kabab", "bbq",
	"barbecue", "street food", "cuisine", "dish", "dishes", "menu", "chef", "darshini", "dhaba", "pub", "pubs",
	"brewery", "breweries", "microbrewery", "cocktails", "sweets", "mithai", "ice cream", "gelato", "shawarma",
	"haleem", "pani puri", "golgappa", "paratha", "parotta", "tiffin", "seafood", "chicken", "mutton", "paneer",
	"sushi", "ramen", "noodles", "snacks", "swiggy", "zomato", "vegetarian", "vegan", "non veg", "non-veg",
	"tasty", "delicious", "cake", "cakes", "bun", "samosa", "kulfi", "falooda", "lassi", "fine dining", "dine",
	"dining", "takeaway", "recommendations for food", "where to eat", "places to eat",
}

var foodRe = func() *regexp.Regexp {
	parts := make([]string, len(foodTerms))
	for i, t := range foodTerms {
		parts[i] = regexp.QuoteMeta(t)
	}
	return regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}])(` + strings.Join(parts, "|") + `)($|[^\p{L}\p{N}])`)
}()

// IsFoodRelated is the keyword check that decides whether a post earns a
// comment-tree fetch. Subreddits or flairs that name food count as food.
func IsFoodRelated(subreddit, flair, title, body string) bool {
	if strings.Contains(strings.ToLower(subreddit), "food") || foodRe.MatchString(flair) {
		return true
	}
	if foodRe.MatchString(title) {
		return true
	}
	if len(body) > 4000 {
		body = body[:4000]
	}
	return foodRe.MatchString(body)
}
