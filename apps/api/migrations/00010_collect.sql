-- +goose Up
-- Collection (phase 2).

-- platform_breakers.blocked_until: a short platform-wide hold that is not a
-- breaker pause (429 reset wait, 403/5xx backoff step, provider quota reset).
-- Persisted so a restart does not hit the platform again too early.
ALTER TABLE platform_breakers ADD COLUMN blocked_until timestamptz;

-- Reddit 48h re-fetch: find due posts by creation time without a seq scan.
CREATE INDEX items_reddit_posts_published_idx ON items (published_at)
    WHERE platform = 'reddit' AND kind = 'post' AND deleted_at IS NULL;

-- +goose Down
DROP INDEX IF EXISTS items_reddit_posts_published_idx;
ALTER TABLE platform_breakers DROP COLUMN IF EXISTS blocked_until;
