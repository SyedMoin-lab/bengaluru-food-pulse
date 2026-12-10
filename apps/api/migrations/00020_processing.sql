-- +goose Up
-- Processing (phase 2). items.metrics belongs to the fetch side, so the
-- rule-based food signal and the LLM hand-off live in their own columns.
--   food_score    0..1 weighted food-lexicon score of title + body text
--   food_related  food_score >= the lexicon threshold (NULL until processed)
--   food_terms    the distinct lexicon terms that matched (for review/debug)
--   enrich_reason why the item was handed to the LLM tier (NULL = not handed);
--                 set even when the enrich job could not be inserted, so a
--                 later backfill can find it
ALTER TABLE items
    ADD COLUMN food_score    real CHECK (food_score BETWEEN 0 AND 1),
    ADD COLUMN food_related  boolean,
    ADD COLUMN food_terms    text[] NOT NULL DEFAULT '{}',
    ADD COLUMN enrich_reason text;

-- "Which items are marked duplicates of X": duplicate cleanup on reprocess and
-- the ON DELETE SET NULL of items.duplicate_of.
CREATE INDEX items_duplicate_of_idx ON items (duplicate_of) WHERE duplicate_of IS NOT NULL;
CREATE INDEX items_enrich_reason_idx ON items (id) WHERE enrich_reason IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS items_enrich_reason_idx;
DROP INDEX IF EXISTS items_duplicate_of_idx;
ALTER TABLE items
    DROP COLUMN IF EXISTS enrich_reason,
    DROP COLUMN IF EXISTS food_terms,
    DROP COLUMN IF EXISTS food_related,
    DROP COLUMN IF EXISTS food_score;
