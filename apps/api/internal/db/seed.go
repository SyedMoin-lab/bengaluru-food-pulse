package db

import (
	"context"
	"fmt"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"bengaluru-food-pulse/api/seeds"
)

type seedRegion struct {
	Name            string       `yaml:"name"`
	Level           string       `yaml:"level"`
	Lat             *float64     `yaml:"lat"`
	Lon             *float64     `yaml:"lon"`
	PincodePrefixes []string     `yaml:"pincode_prefixes"`
	Aliases         []string     `yaml:"aliases"`
	Children        []seedRegion `yaml:"children"`
}

type seedTarget struct {
	Platform string   `yaml:"platform"`
	Kind     string   `yaml:"kind"`
	Value    string   `yaml:"value"`
	Region   []string `yaml:"region"`
}

type seedPrice struct {
	Model                 string  `yaml:"model"`
	InputPerMTok          float64 `yaml:"input_per_mtok"`
	OutputPerMTok         float64 `yaml:"output_per_mtok"`
	CacheWritePerMTok     float64 `yaml:"cache_write_per_mtok"`
	CacheReadPerMTok      float64 `yaml:"cache_read_per_mtok"`
	BatchDiscount         float64 `yaml:"batch_discount"`
	LongContextThreshold  *int    `yaml:"long_context_threshold"`
	LongContextMultiplier float64 `yaml:"long_context_multiplier"`
	SourceURL             string  `yaml:"source_url"`
	VerifiedOn            string  `yaml:"verified_on"`
}

// SeedReport counts what a seed run inserted versus found already present.
type SeedReport struct {
	RegionsInserted int `json:"regions_inserted"`
	RegionsExisting int `json:"regions_existing"`
	AliasesInserted int `json:"aliases_inserted"`
	AliasesExisting int `json:"aliases_existing"`
	TargetsInserted int `json:"targets_inserted"`
	TargetsExisting int `json:"targets_existing"`
	PricesUpserted  int `json:"prices_upserted"`
}

func (r SeedReport) String() string {
	return fmt.Sprintf("regions +%d (=%d), aliases +%d (=%d), targets +%d (=%d), prices %d",
		r.RegionsInserted, r.RegionsExisting, r.AliasesInserted, r.AliasesExisting,
		r.TargetsInserted, r.TargetsExisting, r.PricesUpserted)
}

// Seed loads regions, aliases, targets and model prices idempotently in one
// transaction. Running it twice inserts nothing the second time.
func Seed(ctx context.Context, pool *pgxpool.Pool) (SeedReport, error) {
	var rep SeedReport
	var regions []seedRegion
	if err := yaml.Unmarshal(seeds.Regions, &regions); err != nil {
		return rep, fmt.Errorf("parse regions.yaml: %w", err)
	}
	var targets []seedTarget
	if err := yaml.Unmarshal(seeds.Targets, &targets); err != nil {
		return rep, fmt.Errorf("parse targets.yaml: %w", err)
	}
	var prices []seedPrice
	if err := yaml.Unmarshal(seeds.ModelPrices, &prices); err != nil {
		return rep, fmt.Errorf("parse model_prices.yaml: %w", err)
	}

	err := InTx(ctx, pool, func(tx pgx.Tx) error {
		for _, r := range regions {
			if err := seedRegionTree(ctx, tx, nil, r, &rep); err != nil {
				return err
			}
		}
		for _, t := range targets {
			regionID, err := RegionIDByPath(ctx, tx, t.Region)
			if err != nil {
				return fmt.Errorf("target %s/%s: %w", t.Platform, t.Value, err)
			}
			var inserted bool
			err = tx.QueryRow(ctx, `
				INSERT INTO targets (platform, kind, value, region_id)
				VALUES ($1, $2, $3, $4)
				ON CONFLICT ON CONSTRAINT targets_platform_kind_value_uq DO NOTHING
				RETURNING true`, t.Platform, t.Kind, t.Value, regionID).Scan(&inserted)
			switch {
			case err == pgx.ErrNoRows:
				rep.TargetsExisting++
			case err != nil:
				return fmt.Errorf("seed target %s: %w", t.Value, err)
			default:
				rep.TargetsInserted++
			}
		}
		for _, p := range prices {
			_, err := tx.Exec(ctx, `
				INSERT INTO model_prices (model, input_per_mtok, output_per_mtok, cache_write_per_mtok,
				    cache_read_per_mtok, batch_discount, long_context_threshold, long_context_multiplier,
				    source_url, verified_on, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::date, now())
				ON CONFLICT (model) DO UPDATE SET
				    input_per_mtok = EXCLUDED.input_per_mtok,
				    output_per_mtok = EXCLUDED.output_per_mtok,
				    cache_write_per_mtok = EXCLUDED.cache_write_per_mtok,
				    cache_read_per_mtok = EXCLUDED.cache_read_per_mtok,
				    batch_discount = EXCLUDED.batch_discount,
				    long_context_threshold = EXCLUDED.long_context_threshold,
				    long_context_multiplier = EXCLUDED.long_context_multiplier,
				    source_url = EXCLUDED.source_url,
				    verified_on = EXCLUDED.verified_on,
				    updated_at = now()`,
				p.Model, p.InputPerMTok, p.OutputPerMTok, p.CacheWritePerMTok, p.CacheReadPerMTok,
				p.BatchDiscount, p.LongContextThreshold, p.LongContextMultiplier, p.SourceURL, p.VerifiedOn)
			if err != nil {
				return fmt.Errorf("seed price %s: %w", p.Model, err)
			}
			rep.PricesUpserted++
		}
		return nil
	})
	return rep, err
}

func seedRegionTree(ctx context.Context, tx pgx.Tx, parentID *int64, r seedRegion, rep *SeedReport) error {
	prefixes := r.PincodePrefixes
	if prefixes == nil {
		prefixes = []string{}
	}
	var id int64
	var inserted bool
	err := tx.QueryRow(ctx, `
		INSERT INTO regions (level, parent_id, name, lat, lon, pincode_prefixes)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT ((COALESCE(parent_id, 0)), lower(name)) DO UPDATE SET
		    level = EXCLUDED.level,
		    lat = EXCLUDED.lat,
		    lon = EXCLUDED.lon,
		    pincode_prefixes = EXCLUDED.pincode_prefixes
		RETURNING id, (xmax = 0)`,
		r.Level, parentID, r.Name, r.Lat, r.Lon, prefixes).Scan(&id, &inserted)
	if err != nil {
		return fmt.Errorf("seed region %s: %w", r.Name, err)
	}
	if inserted {
		rep.RegionsInserted++
	} else {
		rep.RegionsExisting++
	}
	for _, a := range r.Aliases {
		var aliasInserted bool
		err := tx.QueryRow(ctx, `
			INSERT INTO region_aliases (region_id, alias) VALUES ($1, $2)
			ON CONFLICT ((lower(alias))) DO UPDATE SET region_id = EXCLUDED.region_id
			RETURNING (xmax = 0)`, id, a).Scan(&aliasInserted)
		if err != nil {
			return fmt.Errorf("seed alias %s: %w", a, err)
		}
		if aliasInserted {
			rep.AliasesInserted++
		} else {
			rep.AliasesExisting++
		}
	}
	for _, c := range r.Children {
		if err := seedRegionTree(ctx, tx, &id, c, rep); err != nil {
			return err
		}
	}
	return nil
}

// RegionIDByPath resolves ["India","Karnataka","Bengaluru"] to a region id.
// An empty path returns nil.
func RegionIDByPath(ctx context.Context, q DBTX, path []string) (*int64, error) {
	if len(path) == 0 {
		return nil, nil
	}
	var parent *int64
	for _, name := range path {
		var id int64
		err := q.QueryRow(ctx, `
			SELECT id FROM regions WHERE COALESCE(parent_id, 0) = COALESCE($1::bigint, 0) AND lower(name) = lower($2)`,
			parent, name).Scan(&id)
		if err != nil {
			return nil, fmt.Errorf("region path %s: %q not found: %w", strings.Join(path, " > "), name, err)
		}
		parent = &id
	}
	return parent, nil
}
