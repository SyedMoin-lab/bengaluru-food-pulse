-- +goose Up
-- Seeded restaurant catalogue: the restaurants to score are fixed, with
-- their aliases (nicknames, abbreviations, misspellings, transliterations)
-- and, where verified, their own Instagram account.

ALTER TABLE restaurants DROP CONSTRAINT IF EXISTS restaurants_category_check;
ALTER TABLE restaurants ADD CONSTRAINT restaurants_category_check
    CHECK (category IN ('restaurant','cafe','bakery','pub','dessert'));
ALTER TABLE restaurants
    ADD COLUMN website          text,
    ADD COLUMN instagram_handle text CHECK (instagram_handle ~ '^[A-Za-z0-9._]{1,30}$'),
    ADD COLUMN seeded           boolean NOT NULL DEFAULT false;

-- One row per way of writing a restaurant's name.
--   alias_fold: folded words (lower case, accents and punctuation removed),
--               generic words kept: "Hotel Empire" -> "hotel empire".
--   alias_norm: restaurants.name_norm rules (generic words dropped), for
--               trigram comparisons: "Hotel Empire" -> "empire".
--   needs_context: the alias is also an ordinary word, a person's name, a
--               brand or a place; a match needs food or area words nearby,
--               or LLM disambiguation.
CREATE TABLE restaurant_aliases (
    id            bigserial PRIMARY KEY,
    restaurant_id bigint NOT NULL REFERENCES restaurants(id) ON DELETE CASCADE,
    alias         text NOT NULL CHECK (btrim(alias) <> ''),
    alias_fold    text NOT NULL CHECK (btrim(alias_fold) <> ''),
    alias_norm    text NOT NULL,
    kind          text NOT NULL CHECK (kind IN ('name','nickname','abbreviation','misspelling','transliteration','handle')),
    script        text NOT NULL DEFAULT 'latin' CHECK (script IN ('latin','kannada','devanagari')),
    needs_context boolean NOT NULL DEFAULT false
);
CREATE UNIQUE INDEX restaurant_aliases_uq ON restaurant_aliases (restaurant_id, lower(alias));
CREATE INDEX restaurant_aliases_fold_idx ON restaurant_aliases (alias_fold);
CREATE INDEX restaurant_aliases_norm_trgm_idx ON restaurant_aliases USING gin (alias_norm gin_trgm_ops);

-- An Instagram account target can belong to a restaurant: its own posts are
-- promotional by definition (weight 0 for scores; used for aliases and
-- display only).
ALTER TABLE targets ADD COLUMN restaurant_id bigint REFERENCES restaurants(id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE targets DROP COLUMN IF EXISTS restaurant_id;
DROP TABLE IF EXISTS restaurant_aliases;
ALTER TABLE restaurants
    DROP COLUMN IF EXISTS seeded,
    DROP COLUMN IF EXISTS instagram_handle,
    DROP COLUMN IF EXISTS website;
ALTER TABLE restaurants DROP CONSTRAINT IF EXISTS restaurants_category_check;
ALTER TABLE restaurants ADD CONSTRAINT restaurants_category_check
    CHECK (category IN ('restaurant','cafe','bakery'));
