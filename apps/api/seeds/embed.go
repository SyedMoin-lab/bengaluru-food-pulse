// Package seeds embeds the idempotent seed data: the Bengaluru region tree,
// the Reddit targets, the restaurant catalogue with aliases, and verified
// model prices.
package seeds

import _ "embed"

//go:embed regions.yaml
var Regions []byte

//go:embed targets.yaml
var Targets []byte

//go:embed restaurants.yaml
var Restaurants []byte

//go:embed model_prices.yaml
var ModelPrices []byte
