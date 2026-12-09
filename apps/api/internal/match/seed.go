package match

import (
	"context"
	"fmt"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/pipeline"
	"bengaluru-food-pulse/api/seeds"
)

// SeedAlias is one way of writing a restaurant's name (seeds/restaurants.yaml).
type SeedAlias struct {
	Alias        string `yaml:"alias"`
	Kind         string `yaml:"kind"`
	NeedsContext bool   `yaml:"needs_context"`
	Script       string `yaml:"script"`
}

// SeedRestaurant is one entry of seeds/restaurants.yaml.
type SeedRestaurant struct {
	Name      string      `yaml:"name"`
	Area      string      `yaml:"area"`
	Category  string      `yaml:"category"`
	Website   string      `yaml:"website"`
	Instagram string      `yaml:"instagram"`
	Aliases   []SeedAlias `yaml:"aliases"`
}

// ParseCatalogue reads the embedded restaurant catalogue.
func ParseCatalogue() ([]SeedRestaurant, error) {
	var out []SeedRestaurant
	if err := yaml.Unmarshal(seeds.Restaurants, &out); err != nil {
		return nil, fmt.Errorf("parse restaurants.yaml: %w", err)
	}
	return out, nil
}

// FoldAlias lower-cases and folds an alias, keeping generic words:
// "Hotel Empire" -> "hotel empire", "Brahmin's" -> "brahmin".
func FoldAlias(alias string) string {
	return strings.Join(pipeline.TokenTexts(pipeline.Tokenize(pipeline.UnescapeEntities(alias))), " ")
}

// CatalogueReport counts what SeedRestaurants wrote.
type CatalogueReport struct {
	Restaurants int
	Aliases     int
	Accounts    int
}

// SeedRestaurants upserts the restaurant catalogue: each restaurant (status
// approved, seeded), its aliases, and its own Instagram account as a target
// linked to it. It is idempotent: aliases are replaced on every run, so an
// alias removed from the YAML disappears from the database.
func SeedRestaurants(ctx context.Context, pool *pgxpool.Pool) (CatalogueReport, error) {
	var rep CatalogueReport
	list, err := ParseCatalogue()
	if err != nil {
		return rep, err
	}
	err = db.InTx(ctx, pool, func(tx pgx.Tx) error {
		for _, r := range list {
			if err := seedOne(ctx, tx, r, &rep); err != nil {
				return fmt.Errorf("restaurant %q: %w", r.Name, err)
			}
		}
		return nil
	})
	return rep, err
}

func seedOne(ctx context.Context, tx pgx.Tx, r SeedRestaurant, rep *CatalogueReport) error {
	regionID, err := db.RegionIDByPath(ctx, tx, []string{"Bengaluru", r.Area})
	if err != nil {
		return fmt.Errorf("area %q: %w", r.Area, err)
	}
	all := make([]string, 0, len(r.Aliases))
	for _, a := range r.Aliases {
		all = append(all, a.Alias)
	}
	var website, handle *string
	if r.Website != "" {
		website = &r.Website
	}
	if r.Instagram != "" {
		handle = &r.Instagram
	}
	var id int64
	err = tx.QueryRow(ctx, `
		INSERT INTO restaurants (name, name_norm, region_id, category, aliases, status, confidence, seeded,
		                         website, instagram_handle)
		VALUES ($1, $2, $3, $4, $5, 'approved', 1, true, $6, $7)
		ON CONFLICT ON CONSTRAINT restaurants_name_region_uq DO UPDATE SET
		    name = EXCLUDED.name, category = EXCLUDED.category, aliases = EXCLUDED.aliases,
		    status = 'approved', confidence = 1, seeded = true, website = EXCLUDED.website,
		    instagram_handle = EXCLUDED.instagram_handle, updated_at = now()
		RETURNING id`,
		CleanDisplayName(r.Name), NormalizeName(r.Name), regionID, r.Category, all, website, handle).Scan(&id)
	if err != nil {
		return err
	}
	rep.Restaurants++
	if _, err := tx.Exec(ctx, `DELETE FROM restaurant_aliases WHERE restaurant_id = $1`, id); err != nil {
		return err
	}
	for _, a := range r.Aliases {
		script := a.Script
		if script == "" {
			script = "latin"
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO restaurant_aliases (restaurant_id, alias, alias_fold, alias_norm, kind, script, needs_context)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			id, a.Alias, FoldAlias(a.Alias), NormalizeName(a.Alias), a.Kind, script, a.NeedsContext); err != nil {
			return fmt.Errorf("alias %q: %w", a.Alias, err)
		}
		rep.Aliases++
	}
	if handle != nil {
		if _, err := tx.Exec(ctx, `
			INSERT INTO targets (platform, kind, value, region_id, restaurant_id)
			VALUES ('instagram', 'ig_account', $1, $2, $3)
			ON CONFLICT ON CONSTRAINT targets_platform_kind_value_uq DO UPDATE SET restaurant_id = EXCLUDED.restaurant_id`,
			*handle, regionID, id); err != nil {
			return fmt.Errorf("instagram target: %w", err)
		}
		rep.Accounts++
	}
	return nil
}
