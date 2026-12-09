package geo

import (
	"context"
	"errors"

	"bengaluru-food-pulse/api/internal/db"
)

// ResolveGuess maps an LLM region guess ("Koramangala, Bangalore",
// "Hyderabad") to an existing region. It matches names and aliases in the
// guess the same way text is matched (context, if non-zero, breaks ties
// between ambiguous names) and falls back to a 6-digit PIN in the guess.
// ok is false when nothing resolves; regions are never created.
func (g *Gazetteer) ResolveGuess(guess string, context int64) (Evidence, bool) {
	if id, amb, ok := g.combineHits(g.Match(guess), context); ok {
		return Evidence{Method: MethodLLM, RegionID: id, Strength: g.strength(MethodLLM, id, amb), Detail: guess}, true
	}
	for _, p := range FindPincodes(guess) {
		if id, _, ok := g.ResolvePincode(p); ok {
			return Evidence{Method: MethodLLM, RegionID: id, Strength: g.strength(MethodLLM, id, false), Detail: guess}, true
		}
	}
	return Evidence{}, false
}

// ApplyLLMGuess folds an LLM region guess into an item's stored region as
// the weakest evidence (see Resolve): it sets the region when the item has
// none, refines it to a descendant, strengthens it when it agrees, and
// otherwise leaves it alone. It is a no-op when the item's stored version is
// not version (the guess is about older text) or the guess does not resolve
// to an existing region. It returns the resulting resolution and whether the
// row changed. Call it in the enrich transaction.
func ApplyLLMGuess(ctx context.Context, q db.DBTX, g *Gazetteer, itemID int64, version int, guess string) (Resolution, bool, error) {
	cur, err := db.GetItemRegion(ctx, q, itemID)
	if errors.Is(err, db.ErrNotFound) {
		return Resolution{}, false, nil
	}
	if err != nil {
		return Resolution{}, false, err
	}
	res := Resolution{Method: cur.Method, Strength: cur.Strength}
	if cur.RegionID != nil {
		res.RegionID = *cur.RegionID
	}
	if cur.Version != version {
		return res, false, nil
	}
	ev, ok := g.ResolveGuess(guess, res.RegionID)
	if !ok {
		return res, false, nil
	}
	next := g.Refine(res, ev)
	if next.RegionID == res.RegionID && next.Method == res.Method && next.Strength == res.Strength {
		return next, false, nil
	}
	id := next.RegionID
	changed, err := db.SetItemRegion(ctx, q, db.ItemRegion{ItemID: itemID, Version: version, RegionID: &id,
		Method: next.Method, Strength: next.Strength})
	return next, changed, err
}
