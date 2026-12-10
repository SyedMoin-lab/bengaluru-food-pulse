# Food Pulse: architecture

Food Pulse collects food and restaurant discussion about Indian cities from
YouTube, Instagram and Reddit, turns it into clean items, and links each item to
restaurants and regions with a confidence score. Everything runs locally: one Go
binary, Postgres 16 and Ollama. Claude Haiku is optional and capped per day.

## Process layout

```
                 ┌───────────────────────── apps/api: one binary (cmd/server) ─────────────────────────┐
 HTTP :8080 ───► │ internal/api      net/http ServeMux, JSON handlers, SSE (/api/events)               │
                 │ internal/jobs     River client: fetch_* / process / enrich_llm* / maintenance queues │
                 │                   periodic schedule (Mon/Wed/Fri 06:00 IST, Reddit every ~20 min)    │
                 │ internal/connectors  youtube · instagram · arcticshift (Reddit archive only)        │
                 │ internal/ratelimit   token bucket per platform, jittered backoff, circuit breaker  │
                 │ internal/pipeline    parse → readable → sanitize → markdown → normalize → hash     │
                 │ internal/geo · internal/match   region and restaurant matching                     │
                 │ internal/llm         Ollama + Claude clients, budget ledger, planner, extractor    │
                 │ internal/events      pg_notify publisher, LISTEN subscriber                        │
                 └──────────────────────────────────────┬──────────────────────────────────────────────┘
                                                        │ pgx v5 pool
                                          Postgres 16 (app tables + River tables)
```

`apps/web` is an empty placeholder; the UI is built in a later step.

## Data flow

1. **Run start.** A run (`crawl_runs`) is created by the schedule, a startup
   catch-up, "Run now" (`POST /api/runs`) or an approved prompt plan. All four
   call `jobs.StartRun`, which in one transaction writes one `crawl_jobs` row
   per target and inserts the River fetch jobs with `InsertManyTx`. River
   uniqueness (`target_id` per clock hour) turns a repeat into a `skipped` job
   rather than a second fetch.
2. **Fetch.** A fetch worker loads the target's cursor, calls its connector,
   stores every raw response in `snapshots` (content-addressed by sha256),
   upserts `items`, records every discovery path in `item_sources`, and
   advances `source_cursors` in the same transaction, only on success. It then
   enqueues one `process_item` job per new or changed item.
3. **Process.** The pipeline normalizes text, hashes the author handle with
   HMAC (raw handles are never stored), computes `content_hash` and a 64-bit
   simhash, deduplicates, resolves the region and matches restaurants.
4. **Enrich.** Ambiguous items go to Ollama; Claude Haiku is used only for low
   Ollama confidence, high-value items or a calibration sample, and only
   after the budget ledger reserves the worst-case cost.
5. **Events.** Status changes are published with `pg_notify('crawl_events')`
   inside the same transactions, so listeners never see uncommitted state;
   `/api/events` streams them as SSE.

## Key decisions

| Decision | Why |
|---|---|
| Reddit only through the Arctic Shift archive API | No requests to any reddit.com domain, by rule. |
| River on Postgres instead of a separate broker | One dependency; jobs are inserted in the same transaction as the rows that need them. |
| `raw_hash` (fetch time) separate from `content_hash` (processing) | The fetch upsert decides `version` bumps without running the pipeline; metric-only changes (score, views) never bump the version. |
| `body_raw` stored per item | The process job reads one item's own raw text instead of re-parsing a 100-item page snapshot. Snapshots still keep the full raw response. |
| Simhash split into four 16-bit band columns | Hamming distance ≤ 3 implies at least one equal band (pigeonhole), so near-duplicate lookups use plain btree indexes. |
| `item_sources` unique with `NULLS NOT DISTINCT` | A source path with no query still deduplicates (Postgres 15+). |
| `quota_usage` increments with a conditional upsert | `AddQuota` adds only while `used + n <= cap`; tested with 80 concurrent callers against a cap of 50. |
| `platform_breakers` table | Breaker state (pauses today, rate halving) survives a restart. |
| Cursor upsert keeps the later watermark | A watermark never moves backwards even if an older page commits last. |
| Model prices in `model_prices`, seeded from a verified page | Cost settlement reads prices from the database, not constants. |

## Schema (migration 00001)

| Table | Purpose |
|---|---|
| `regions`, `region_aliases` | Region tree (country → state → district → city → locality) and aliases (unique on `lower(alias)`). |
| `targets` | What to fetch: platform + kind + value, region, budget, cadence. Kind is checked against platform. |
| `source_cursors` | Per-target watermark (timestamp + id) and next page token. |
| `crawl_runs`, `crawl_jobs` | A run and its per-target jobs, with LLM cap/reserved/spent for prompt runs. |
| `snapshots` | Raw responses, unique by sha256. |
| `items` | One row per platform item; generated `tsv` for full-text search; trigram index on short bodies. |
| `item_sources` | Every discovery path of an item (Source 1, 2, 3 in the API). |
| `restaurants`, `mentions` | Matched entities and their item mentions with confidence and review status. |
| `extractions` | Every LLM or rule extraction with model, prompt id and prompt sha256. |
| `llm_budget_day`, `llm_ledger`, `model_prices` | Daily cap ledger with reservations, settled costs and prices. |
| `quota_usage`, `platform_breakers` | Daily platform quotas and breaker state. |

Migration version ranges: 00001-00009 foundation, 00010-00019 collection,
00020-00029 processing, 00030-00039 LLM layer, 00040-00049 planner/API/events.

## Configuration

Secrets and machine settings come from the environment (`.env`, see
`.env.example`). Limits, cadence, allowlists and confidence weights come from
`apps/api/config.yaml`, which overrides `config.Default()`. All "per day"
limits use the Asia/Kolkata calendar day (`Config.Day`).

## Local services

`docker-compose.yml` runs `postgres:16` on host port 5433 (a native Postgres
commonly holds 5432) with a named volume. The `ollama/ollama` service is behind
the `ollama` compose profile because a native Ollama may already hold port
11434; the API only needs `OLLAMA_URL`. Without Docker, run a native
Postgres 16 and point `DATABASE_URL` at it, and install Ollama natively.
