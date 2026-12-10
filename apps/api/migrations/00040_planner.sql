-- +goose Up
-- Prompt-driven runs record which planner prompt produced their plan.
ALTER TABLE crawl_runs
    ADD COLUMN prompt_id     text,
    ADD COLUMN prompt_sha256 text;

-- +goose Down
ALTER TABLE crawl_runs
    DROP COLUMN IF EXISTS prompt_sha256,
    DROP COLUMN IF EXISTS prompt_id;
