// Package seeds embeds the idempotent seed data: the region tree with aliases,
// the Reddit targets, and verified model prices.
package seeds

import _ "embed"

//go:embed regions.yaml
var Regions []byte

//go:embed targets.yaml
var Targets []byte

//go:embed model_prices.yaml
var ModelPrices []byte
