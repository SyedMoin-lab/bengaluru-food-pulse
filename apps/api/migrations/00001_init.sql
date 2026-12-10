-- +goose Up
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE EXTENSION IF NOT EXISTS unaccent;

-- Immutable lower(unaccent(x)) so it can be used in indexes and stable queries.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION pulse_norm(t text) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE STRICT
AS $$ SELECT lower(public.unaccent('public.unaccent'::regdictionary, t)) $$;
-- +goose StatementEnd

-- ---------------------------------------------------------------- geography
CREATE TABLE regions (
    id               bigserial PRIMARY KEY,
    level            text NOT NULL CHECK (level IN ('country','state','district','city','locality')),
    parent_id        bigint REFERENCES regions(id) ON DELETE RESTRICT,
    name             text NOT NULL CHECK (btrim(name) <> ''),
    lat              double precision CHECK (lat BETWEEN -90 AND 90),
    lon              double precision CHECK (lon BETWEEN -180 AND 180),
    pincode_prefixes text[] NOT NULL DEFAULT '{}',
    created_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT regions_root_is_country CHECK ((level = 'country') = (parent_id IS NULL))
);
CREATE UNIQUE INDEX regions_parent_name_uq ON regions (COALESCE(parent_id, 0), lower(name));
CREATE INDEX regions_parent_idx ON regions (parent_id);

CREATE TABLE region_aliases (
    id        bigserial PRIMARY KEY,
    region_id bigint NOT NULL REFERENCES regions(id) ON DELETE CASCADE,
    alias     text NOT NULL CHECK (btrim(alias) <> '')
);
CREATE UNIQUE INDEX region_aliases_alias_uq ON region_aliases (lower(alias));
CREATE INDEX region_aliases_region_idx ON region_aliases (region_id);

-- ---------------------------------------------------------------- targets and runs
CREATE TABLE targets (
    id           bigserial PRIMARY KEY,
    platform     text NOT NULL CHECK (platform IN ('youtube','instagram','reddit')),
    kind         text NOT NULL CHECK (kind IN ('channel','query','ig_account','hashtag','subreddit')),
    value        text NOT NULL CHECK (btrim(value) <> ''),
    region_id    bigint REFERENCES regions(id) ON DELETE SET NULL,
    enabled      boolean NOT NULL DEFAULT true,
    cadence      text NOT NULL DEFAULT 'mwf',
    budget_items integer NOT NULL DEFAULT 200 CHECK (budget_items BETWEEN 1 AND 10000),
    budget_pages integer NOT NULL DEFAULT 5 CHECK (budget_pages BETWEEN 1 AND 100),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT targets_platform_kind_value_uq UNIQUE (platform, kind, value),
    CONSTRAINT targets_kind_matches_platform CHECK (
        (platform = 'youtube'   AND kind IN ('channel','query')) OR
        (platform = 'instagram' AND kind IN ('ig_account','hashtag')) OR
        (platform = 'reddit'    AND kind = 'subreddit')
    )
);
CREATE INDEX targets_enabled_idx ON targets (platform) WHERE enabled;

CREATE TABLE crawl_runs (
    id               bigserial PRIMARY KEY,
    trigger          text NOT NULL CHECK (trigger IN ('schedule','manual','catchup','prompt')),
    user_prompt      text,
    plan             jsonb,
    plan_hash        text,
    estimates        jsonb NOT NULL DEFAULT '{}',
    llm_cap_usd      numeric(12,6),
    llm_reserved_usd numeric(12,6) NOT NULL DEFAULT 0 CHECK (llm_reserved_usd >= 0),
    llm_spent_usd    numeric(12,6) NOT NULL DEFAULT 0 CHECK (llm_spent_usd >= 0),
    status           text NOT NULL DEFAULT 'queued'
                     CHECK (status IN ('draft','queued','running','succeeded','partial','failed','cancelled')),
    stats            jsonb NOT NULL DEFAULT '{}',
    created_at       timestamptz NOT NULL DEFAULT now(),
    approved_at      timestamptz,
    started_at       timestamptz,
    finished_at      timestamptz,
    CONSTRAINT crawl_runs_prompt_has_text CHECK (trigger <> 'prompt' OR user_prompt IS NOT NULL)
);
CREATE INDEX crawl_runs_trigger_created_idx ON crawl_runs (trigger, created_at DESC);
CREATE INDEX crawl_runs_status_idx ON crawl_runs (status);

CREATE TABLE source_cursors (
    target_id       bigint PRIMARY KEY REFERENCES targets(id) ON DELETE CASCADE,
    watermark_ts    timestamptz,
    watermark_id    text,
    next_page_token text,
    last_run_id     bigint REFERENCES crawl_runs(id) ON DELETE SET NULL,
    updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE crawl_jobs (
    id            bigserial PRIMARY KEY,
    run_id        bigint NOT NULL REFERENCES crawl_runs(id) ON DELETE CASCADE,
    target_id     bigint NOT NULL REFERENCES targets(id) ON DELETE CASCADE,
    river_job_id  bigint,
    status        text NOT NULL DEFAULT 'queued'
                  CHECK (status IN ('queued','running','snoozed','succeeded','failed','skipped','cancelled')),
    attempts      integer NOT NULL DEFAULT 0,
    items_new     integer NOT NULL DEFAULT 0,
    items_updated integer NOT NULL DEFAULT 0,
    quota_used    integer NOT NULL DEFAULT 0,
    error         text,
    created_at    timestamptz NOT NULL DEFAULT now(),
    started_at    timestamptz,
    finished_at   timestamptz,
    CONSTRAINT crawl_jobs_run_target_uq UNIQUE (run_id, target_id)
);
CREATE INDEX crawl_jobs_run_idx ON crawl_jobs (run_id);
CREATE INDEX crawl_jobs_target_idx ON crawl_jobs (target_id, created_at DESC);

-- ---------------------------------------------------------------- raw capture
CREATE TABLE snapshots (
    id          bigserial PRIMARY KEY,
    sha256      bytea NOT NULL CHECK (octet_length(sha256) = 32),
    url         text,
    mime        text NOT NULL,
    raw         bytea NOT NULL,
    markdown    text,
    fetched_at  timestamptz NOT NULL DEFAULT now(),
    http_status integer,
    CONSTRAINT snapshots_sha256_uq UNIQUE (sha256)
);

CREATE TABLE items (
    id                bigserial PRIMARY KEY,
    platform          text NOT NULL CHECK (platform IN ('youtube','instagram','reddit')),
    external_id       text NOT NULL,
    kind              text NOT NULL CHECK (kind IN ('video','post','comment')),
    parent_item_id    bigint REFERENCES items(id) ON DELETE SET NULL,
    url               text,
    title             text,
    body_raw          text,
    body_format       text NOT NULL DEFAULT 'text' CHECK (body_format IN ('text','markdown','html')),
    body_md           text,
    body_text         text,
    author_hash       text,
    published_at      timestamptz,
    metrics           jsonb NOT NULL DEFAULT '{}',
    links             text[] NOT NULL DEFAULT '{}',
    images            text[] NOT NULL DEFAULT '{}',
    platform_location text,
    raw_hash          bytea,
    content_hash      bytea,
    simhash           bigint,
    sim_b0            integer GENERATED ALWAYS AS (((simhash >> 48) & 65535)::integer) STORED,
    sim_b1            integer GENERATED ALWAYS AS (((simhash >> 32) & 65535)::integer) STORED,
    sim_b2            integer GENERATED ALWAYS AS (((simhash >> 16) & 65535)::integer) STORED,
    sim_b3            integer GENERATED ALWAYS AS ((simhash & 65535)::integer) STORED,
    word_count        integer,
    duplicate_of      bigint REFERENCES items(id) ON DELETE SET NULL,
    region_id         bigint REFERENCES regions(id) ON DELETE SET NULL,
    region_method     text,
    region_strength   real,
    version           integer NOT NULL DEFAULT 1,
    processed_version integer NOT NULL DEFAULT 0,
    needs_processing  boolean NOT NULL DEFAULT true,
    deleted_at        timestamptz,
    first_seen_at     timestamptz NOT NULL DEFAULT now(),
    last_seen_at      timestamptz NOT NULL DEFAULT now(),
    refreshed_at      timestamptz NOT NULL DEFAULT now(),
    tsv               tsvector GENERATED ALWAYS AS (
                          setweight(to_tsvector('english', coalesce(title, '')), 'A') ||
                          setweight(to_tsvector('english', coalesce(body_text, '')), 'B')
                      ) STORED,
    CONSTRAINT items_platform_external_uq UNIQUE (platform, external_id)
);
CREATE INDEX items_tsv_idx ON items USING gin (tsv);
CREATE INDEX items_published_idx ON items (published_at DESC, id DESC);
CREATE INDEX items_region_idx ON items (region_id);
CREATE INDEX items_parent_idx ON items (parent_item_id);
CREATE INDEX items_content_hash_idx ON items (content_hash);
CREATE INDEX items_sim_b0_idx ON items (sim_b0);
CREATE INDEX items_sim_b1_idx ON items (sim_b1);
CREATE INDEX items_sim_b2_idx ON items (sim_b2);
CREATE INDEX items_sim_b3_idx ON items (sim_b3);
CREATE INDEX items_needs_processing_idx ON items (id) WHERE needs_processing AND deleted_at IS NULL;
CREATE INDEX items_short_body_trgm_idx ON items USING gin (body_text gin_trgm_ops) WHERE word_count < 50;
CREATE INDEX items_refresh_idx ON items (platform, refreshed_at) WHERE deleted_at IS NULL;

CREATE TABLE item_sources (
    id             bigserial PRIMARY KEY,
    item_id        bigint NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    source_url     text NOT NULL,
    discovered_via text NOT NULL CHECK (discovered_via IN (
                       'yt_search','yt_channel_playlist','ig_account','ig_hashtag',
                       'reddit_listing','reddit_comment_tree','manual')),
    query          text,
    parent_item_id bigint REFERENCES items(id) ON DELETE SET NULL,
    run_id         bigint REFERENCES crawl_runs(id) ON DELETE SET NULL,
    job_id         bigint REFERENCES crawl_jobs(id) ON DELETE SET NULL,
    snapshot_id    bigint REFERENCES snapshots(id) ON DELETE SET NULL,
    http_status    integer,
    first_seen_at  timestamptz NOT NULL DEFAULT now(),
    last_seen_at   timestamptz NOT NULL DEFAULT now(),
    seen_count     integer NOT NULL DEFAULT 1,
    CONSTRAINT item_sources_uq UNIQUE NULLS NOT DISTINCT (item_id, source_url, discovered_via, query)
);
CREATE INDEX item_sources_item_idx ON item_sources (item_id);
CREATE INDEX item_sources_run_idx ON item_sources (run_id);

-- ---------------------------------------------------------------- entities
CREATE TABLE restaurants (
    id           bigserial PRIMARY KEY,
    name         text NOT NULL CHECK (btrim(name) <> ''),
    name_norm    text NOT NULL CHECK (btrim(name_norm) <> ''),
    region_id    bigint REFERENCES regions(id) ON DELETE SET NULL,
    category     text NOT NULL DEFAULT 'restaurant' CHECK (category IN ('restaurant','cafe','bakery')),
    aliases      text[] NOT NULL DEFAULT '{}',
    status       text NOT NULL DEFAULT 'candidate' CHECK (status IN ('candidate','approved','rejected')),
    merged_into  bigint REFERENCES restaurants(id) ON DELETE SET NULL,
    confidence   real NOT NULL DEFAULT 0 CHECK (confidence BETWEEN 0 AND 1),
    source_count integer NOT NULL DEFAULT 0,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT restaurants_not_self_merged CHECK (merged_into IS NULL OR merged_into <> id),
    CONSTRAINT restaurants_name_region_uq UNIQUE NULLS NOT DISTINCT (name_norm, region_id)
);
CREATE INDEX restaurants_name_norm_trgm_idx ON restaurants USING gin (name_norm gin_trgm_ops);
CREATE INDEX restaurants_region_status_idx ON restaurants (region_id, status);

CREATE TABLE mentions (
    id            bigserial PRIMARY KEY,
    restaurant_id bigint NOT NULL REFERENCES restaurants(id) ON DELETE CASCADE,
    item_id       bigint NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    dishes        text[] NOT NULL DEFAULT '{}',
    sentiment     text CHECK (sentiment IN ('positive','mixed','negative')),
    price_hint    text,
    evidence_span text,
    confidence    real NOT NULL DEFAULT 0 CHECK (confidence BETWEEN 0 AND 1),
    method        text NOT NULL CHECK (method IN ('alias','trigram','ollama','claude','manual')),
    model         text,
    prompt_sha256 text,
    review_status text NOT NULL DEFAULT 'hidden' CHECK (review_status IN ('approved','review','hidden','rejected')),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT mentions_restaurant_item_uq UNIQUE (restaurant_id, item_id)
);
CREATE INDEX mentions_item_idx ON mentions (item_id);
CREATE INDEX mentions_review_idx ON mentions (review_status, confidence DESC);

CREATE TABLE extractions (
    id                  bigserial PRIMARY KEY,
    item_id             bigint NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    item_version        integer NOT NULL DEFAULT 1,
    snapshot_id         bigint REFERENCES snapshots(id) ON DELETE SET NULL,
    method              text NOT NULL CHECK (method IN ('alias','trigram','ollama','claude','manual')),
    model               text,
    prompt_id           text,
    prompt_sha256       text,
    output              jsonb NOT NULL DEFAULT '{}',
    confidence          real CHECK (confidence BETWEEN 0 AND 1),
    injection_suspected boolean NOT NULL DEFAULT false,
    ledger_id           bigint,
    created_at          timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT extractions_idempotent_uq UNIQUE NULLS NOT DISTINCT (item_id, item_version, method, prompt_sha256)
);
CREATE INDEX extractions_item_idx ON extractions (item_id);

-- ---------------------------------------------------------------- LLM spend
CREATE TABLE model_prices (
    model                  text PRIMARY KEY,
    input_per_mtok         numeric(12,6) NOT NULL CHECK (input_per_mtok >= 0),
    output_per_mtok        numeric(12,6) NOT NULL CHECK (output_per_mtok >= 0),
    cache_write_per_mtok   numeric(12,6) NOT NULL CHECK (cache_write_per_mtok >= 0),
    cache_read_per_mtok    numeric(12,6) NOT NULL CHECK (cache_read_per_mtok >= 0),
    batch_discount         numeric(4,3) NOT NULL DEFAULT 0.5 CHECK (batch_discount BETWEEN 0 AND 1),
    long_context_threshold integer,
    long_context_multiplier numeric(6,3) NOT NULL DEFAULT 1,
    source_url             text,
    verified_on            date,
    updated_at             timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE llm_budget_day (
    day          date PRIMARY KEY,
    cap_usd      numeric(12,6) NOT NULL CHECK (cap_usd >= 0),
    reserved_usd numeric(12,6) NOT NULL DEFAULT 0 CHECK (reserved_usd >= 0),
    spent_usd    numeric(12,6) NOT NULL DEFAULT 0 CHECK (spent_usd >= 0)
);

CREATE TABLE llm_ledger (
    id                 bigserial PRIMARY KEY,
    day                date NOT NULL,
    run_id             bigint REFERENCES crawl_runs(id) ON DELETE SET NULL,
    job_id             bigint,
    model              text NOT NULL,
    purpose            text NOT NULL DEFAULT 'extract' CHECK (purpose IN ('extract','plan')),
    status             text NOT NULL DEFAULT 'reserved' CHECK (status IN ('reserved','settled','expired')),
    reserved_usd       numeric(12,6) NOT NULL DEFAULT 0,
    actual_usd         numeric(12,6),
    input_tokens       integer,
    output_tokens      integer,
    cache_write_tokens integer,
    cache_read_tokens  integer,
    request_id         text,
    batch_id           text,
    batch_custom_id    text,
    error              text,
    created_at         timestamptz NOT NULL DEFAULT now(),
    settled_at         timestamptz
);
CREATE INDEX llm_ledger_day_idx ON llm_ledger (day);
CREATE INDEX llm_ledger_reserved_idx ON llm_ledger (created_at) WHERE status = 'reserved';
CREATE INDEX llm_ledger_batch_idx ON llm_ledger (batch_id) WHERE batch_id IS NOT NULL;

-- ---------------------------------------------------------------- quotas and breakers
CREATE TABLE quota_usage (
    day      date NOT NULL,
    platform text NOT NULL,
    metric   text NOT NULL,
    used     bigint NOT NULL DEFAULT 0 CHECK (used >= 0),
    CONSTRAINT quota_usage_pk PRIMARY KEY (day, platform, metric)
);

CREATE TABLE platform_breakers (
    platform             text PRIMARY KEY,
    state                text NOT NULL DEFAULT 'closed' CHECK (state IN ('closed','open','half_open','stopped')),
    consecutive_failures integer NOT NULL DEFAULT 0,
    paused_until         timestamptz,
    pauses_day           date,
    pauses_today         integer NOT NULL DEFAULT 0,
    rate_factor          real NOT NULL DEFAULT 1,
    rate_factor_until    timestamptz,
    last_error           text,
    updated_at           timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS platform_breakers, quota_usage, llm_ledger, llm_budget_day, model_prices,
    extractions, mentions, restaurants, item_sources, items, snapshots, crawl_jobs, source_cursors,
    crawl_runs, targets, region_aliases, regions CASCADE;
DROP FUNCTION IF EXISTS pulse_norm(text);
