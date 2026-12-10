# Progress log

Every entry lists only what was run on this machine, with the real output.

Machine: Windows 11, Go 1.27.0, pnpm 12.16.1, Node 26.13.0, Docker 29.9.2,
native Ollama 0.40.21 (model `qwen2.5:3b`, pulled 2026-12-09), native
Postgres 18 on port 5432 (not used; compose Postgres 16 runs on 5433).

---

## Phase 1: foundation and database (2026-12-09)

### Versions checked before use

Checked with `go list -m -versions` on 2026-12-09 and pinned in `apps/api/go.mod`:

| Module | Version |
|---|---|
| github.com/riverqueue/river (+ riverpgxv5, rivermigrate) | v0.51.2 |
| github.com/jackc/pgx/v5 | v5.13.0 |
| github.com/pressly/goose/v3 | v3.30.2 |
| github.com/goccy/go-yaml | v1.19.2 |
| github.com/joho/godotenv | v1.5.1 (v1.6.0 is still a pre-release) |
| turbo (npm) | 2.11.14 |

River v0.51.2 and goose v3.30.2 declare `go 1.26.0`, so `go.mod` says
`go 1.26.0` (meets the "Go 1.24+" floor).

Read from the module source rather than memory: River `NewClient`,
`InsertManyTx`, `JobSnooze`, `ClientFromContext`, `PeriodicSchedule.Next`,
`UniqueOpts{ByArgs, ByPeriod}` with the `river:"unique"` field tag;
`rivermigrate.New(...).Migrate(ctx, DirectionUp, nil)`; goose
`NewProvider(DialectPostgres, *sql.DB, fs.FS).Up`.

Claude Haiku 5.5 prices verified on
https://platform.claude.com/docs/en/about-claude/pricing (2026-12-09), prompts
up to 100,000 tokens: input $0.10, 5-minute cache write $0.125, cache read
$0.01, output $0.50 per MTok; Batch API 50% off; prompts over 100,000 tokens pay
5x. Seeded into `model_prices`.

### Built

- Monorepo: `package.json`, `pnpm-workspace.yaml`, `turbo.json` (tasks dev,
  build, test, lint, migrate, seed), `apps/api/package.json` wrapping Go
  commands, `apps/web` placeholder README.
- `docker-compose.yml`: postgres:16 (host port 5433, volume `pgdata`),
  ollama/ollama (volume `ollama`, behind the `ollama` profile because native
  Ollama holds 11434 on this machine).
- `.env.example`, `.gitignore` (`.env` ignored; confirmed with `git check-ignore`).
- Migration `00001_init.sql`: every table from the spec plus
  `platform_breakers`; extensions pg_trgm and unaccent; constraints and
  indexes as listed in ARCHITECTURE.md.
- `internal/config`: env + `.env` + `config.yaml` over `Default()`.
- `internal/db`: pool, goose (embedded) + rivermigrate at startup, health
  check, seeds, and the shared SQL: item upsert with version bump on content
  change, item sources, content-addressed snapshots, cursors (same-tx advance,
  never backwards), atomic quota increments, targets, runs, crawl jobs, regions.
- `internal/model`: shared types (`FetchedItem`, `FetchResult`, `Cursor`, ...).
- `internal/jobs`: River client with all queues, job args (`FetchArgs` unique by
  target per hour, `ProcessItemArgs`, `EnrichLLMArgs`), and `StartRun`, the
  single run-start path.
- `internal/events`: `pg_notify` publisher on `crawl_events`.
- `internal/api`: ServeMux, CORS for localhost:3000, request logging, panic
  recovery, `GET /health`.
- `internal/pipeline/author.go`: HMAC-SHA256 author hashing (needed by fetch
  workers before any write).
- `cmd/server`: `serve` (default), `migrate`, `seed`; graceful shutdown.
- Seeds: 18 regions, 7 aliases, 5 Reddit targets, 1 model price row.

### Files created

```
package.json  pnpm-workspace.yaml  turbo.json  docker-compose.yml  .env.example  .gitignore
apps/web/README.md  apps/web/package.json
apps/api/package.json  apps/api/go.mod  apps/api/go.sum  apps/api/config.yaml
apps/api/cmd/server/{main.go, wire.go, main_test.go}
apps/api/internal/config/{config.go, config_test.go}
apps/api/internal/db/{db.go, seed.go, items.go, cursors.go, quota.go, targets.go, runs.go, regions.go, db_test.go}
apps/api/internal/model/{model.go, hash.go}
apps/api/internal/events/events.go
apps/api/internal/jobs/{jobs.go, args.go, start_run.go, maintenance.go, fetch_workers.go, process_workers.go, enrich_workers.go, schedule.go}
apps/api/internal/api/{server.go, routes.go, health.go}
apps/api/internal/pipeline/author.go
apps/api/internal/testdb/testdb.go
apps/api/migrations/{embed.go, 00001_init.sql}
apps/api/seeds/{embed.go, regions.yaml, targets.yaml, model_prices.yaml}
docs/{ARCHITECTURE.md, API.md, PROGRESS.md}
```

### Commands run and output

`docker compose up -d postgres`:
```
 Container food-pulse-postgres-1 Started
```

`go build -o bin/server.exe ./cmd/server` then `./bin/server.exe` (startup log, timestamps removed):
```
{"level":"INFO","msg":"river migration applied","version":1}
... versions 2-7 ...
{"level":"INFO","msg":"river migration applied","version":8}
{"level":"INFO","msg":"migration applied","version":1,"file":"00001_init.sql","duration":777480100}
{"level":"INFO","msg":"database schema ready","goose_version":1}
{"level":"INFO","msg":"seed complete","report":"regions +18 (=0), aliases +7 (=0), targets +5 (=0), prices 1"}
{"level":"INFO","msg":"river started","queues":{"FetchYouTube":2,"FetchInstagram":1,"FetchReddit":1,"Process":8,"EnrichLLM":1,"EnrichLLMBatch":1,"Maintenance":1}}
{"level":"INFO","msg":"http listening","addr":":8080"}
```

`curl -s -w "\nHTTP %{http_code}\n" http://localhost:8080/health`:
```
{"status":"ok","db":{"ok":true,"schema_version":1,"server_version":"16.15 (Debian 16.15-1.pgdg13+2)"},"time":"2026-12-09T09:18:37.0868969Z"}
HTTP 200
```

`./bin/server.exe seed` (second load, idempotent):
```
{"level":"INFO","msg":"seed complete","report":"regions +0 (=18), aliases +0 (=7), targets +0 (=5), prices 1"}
```

Row check in psql: `regions 18, region_aliases 7, targets 5, model_prices 1`;
`india → India (country)`, `bangalore`/`bangalorefoodies → Bengaluru (city)`,
`hyderabad → Hyderabad`, `Chennai → Chennai`; extensions `pg_trgm, plpgsql, unaccent`.

`pnpm install` then `pnpm turbo run build lint`:
```
@food-pulse/api:lint: $ go vet ./...
@food-pulse/api:build: $ go build ./...
 Tasks:    2 successful, 2 total
```

`gofmt -l .` (after formatting): no output. `go vet ./...`: no output.

`go test -count=1 -v ./cmd/server ./internal/db ./internal/config`:
```
--- PASS: TestServeHealthAndGracefulShutdown (2.82s)
--- PASS: TestSeedIsIdempotent (2.80s)
--- PASS: TestUpsertItemVersionBumpsOnlyOnContentChange (1.63s)
--- PASS: TestItemSourcesAndSnapshotsDedupe (1.79s)
--- PASS: TestAddQuotaNeverExceedsCapUnderConcurrency (1.43s)
--- PASS: TestCursorNeverMovesBackwards (1.22s)
--- PASS: TestDefaultValidates (0.00s)
--- PASS: TestLoadReadsYAMLDurationsAndEnv (0.01s)
--- PASS: TestDayUsesIST (0.00s)
ok  	food-pulse/api/cmd/server	3.184s
ok  	food-pulse/api/internal/db	9.226s
ok  	food-pulse/api/internal/config	2.395s
```

Database tests create a throwaway database per test through
`TEST_DATABASE_URL` and drop it afterwards; they skip when it is unset.

### Tests: 9 passing, 0 failing

Graceful shutdown is tested by running `serve` with a cancelable context (the
same path SIGINT/SIGTERM take): `/health` answers 200, then after cancel
`serve` returns nil and the port stops accepting connections. Sending Ctrl+C
to a background process is not reliable on Windows, so the signal itself was
not sent by hand.

### Open issues

- `CONTACT_EMAIL` is empty in the local `.env`. The Arctic Shift User-Agent
  needs a contact email; until one is set it says the contact is not
  configured. Setting it is the owner's decision.
- Region coordinates and pincode prefixes are approximate matching hints, not
  checked against an authoritative gazetteer.
- No YouTube, Meta or Anthropic credentials are configured on this machine.

---

## Phase 2: collection and processing (2026-12-09)

Built by two subagents in parallel, each in its own git worktree
(`phase2-collect`, `phase2-process`, both from `d0a2430`) with disjoint file
ownership. The lead reviewed both, re-ran their suites, squash-merged both
branches (no conflicts) and fixed the integration points listed below.

### Built: collection (subagent A)

- `internal/connectors`: `Connector` interface (`Platform()`,
  `Fetch(ctx, target, cursor, budget)`), shared HTTP client with an honest
  User-Agent, a transport-level guard that refuses reddit.com, redd.it,
  reddit.app.link, redditmedia.com and redditstatic.com by DNS label (so
  arctic-shift.photon-reddit.com is allowed), and credential redaction for
  stored URLs and logs.
- `arcticshift`: posts search (oldest-first from watermark − 1h, gap-free),
  comments search, comment trees, posts-by-ids for the 48h final-score
  re-fetch; `fields=` and `limit=100` always; timeout response halves the limit.
- `youtube`: channel → uploads playlist → playlistItems until the watermark;
  search.list with `publishedAfter`, its own 100-calls/day cap; videos.list in
  50s; commentThreads.list with a page budget; units against 10,000/day.
- `instagram`: Graph API v27.0 `business_discovery` for ig_account targets;
  hashtag targets behind `instagram.hashtags_enabled` (off).
- `internal/ratelimit`: one gate per platform (token bucket, min interval +
  jitter, backoff honoring Retry-After / X-RateLimit-Reset, breaker persisted in
  `platform_breakers`), `ratelimit.Status` for GET /api/quotas.
- Jobs: `fetch_target` (one transaction: snapshots with author fields hashed,
  items, item_sources, cursor, process_item enqueue, counters, events),
  `reddit_comment_tree` (food posts only, 300/day), `reddit_refetch` (48h),
  `youtube_refresh` (daily; deletes what cannot be refreshed within 30 days),
  `scheduled_run` (Mon/Wed/Fri 06:00 IST), `reddit_poll` (~20 min), startup
  catch-up, and `jobs.LaunchRun`, the one run-start path.
- Migration `00010_collect.sql`: `crawl_runs.purpose` (`full`/`reddit_poll`),
  `platform_breakers.blocked_until`, an index for due Reddit posts.

### Built: processing (subagent B)

- `internal/pipeline`: parse (API fields, goquery), readability
  (codeberg.org/readeck/go-readability/v2, MIT), bluemonday UGCPolicy,
  html-to-markdown v2 with absolute links, safe markdown for Reddit bodies,
  NFKC + whitespace + tracking-param stripping + folded copy, author HMAC,
  content_hash, 64-bit simhash (unigram + bigram features), near-duplicate
  detection (Hamming ≤ 3 via band columns; < 50 words: exact hash or
  pg_trgm similarity ≥ 0.9).
- `internal/geo`: gazetteer from regions + aliases + pincodes; resolution
  order platform location > target > alias (longest first, locality implies
  city) > pincode > LLM guess (existing regions only), with refinement to a
  more specific descendant.
- `internal/match`: name normalization dropping generic words, alias index +
  pg_trgm `word_similarity` scan, idempotent candidate creation, logistic
  confidence with config weights, routing approved ≥ 0.85 / review ≥ 0.50 /
  hidden, mention upsert, highlight offsets.
- `process_item` worker (8 workers): one transaction, version guard,
  idempotent, rule extractions recorded, ambiguous food items handed to
  `enrich_llm` (worker arrives in phase 3).
- Migration `00020_processing.sql`: `items.food_score`, `food_related`,
  `food_terms`, `enrich_reason`.

### Lead's integration changes

- `db.UpsertItem`: links and images are kept when the raw content is
  unchanged (found by subagent B: a re-seen item overwrote the pipeline's
  extracted links). Regression assertion added to
  `TestUpsertItemVersionBumpsOnlyOnContentChange`.
- `config.yaml`: `instagram.graph_version: v27.0` set explicitly (subagent A
  verified v27.0 as the latest on Meta's changelog, introduced 2026-11-04).
- `config.Load`: `SCHEDULE_ENABLED=false` env override, so a controlled manual
  run is not preceded by a startup catch-up crawl.
- `go mod tidy` (direct imports no longer marked indirect).

### Files created

```
migrations/00010_collect.sql  migrations/00020_processing.sql
internal/connectors/{connector,http,incremental}.go (+ tests)
internal/connectors/arcticshift/{client,fetch,food}.go (+ tests, smoke_test.go, testdata/)
internal/connectors/youtube/{client,fetch}.go (+ test)
internal/connectors/instagram/{client,fetch}.go (+ test)
internal/ratelimit/{backoff,clock,errors,gate,gates,status,store}.go (+ tests)
internal/db/{collect_breakers,collect_items,collect_runs,collect_youtube,process_dedup,process_items}.go
internal/geo/{cache,gazetteer,llm,pincode,resolve}.go, geotest/geotest.go (+ tests)
internal/match/{confidence,food,highlight,index,mention,normalize,resolve,scan}.go (+ tests)
internal/pipeline/{dedup,fold,html,markdown,normalize,phrase,pipeline,simhash}.go (+ tests)
internal/jobs/{fetch_worker,fetch_persist,fetch_scrub,fetch_reddit,comment_tree,refresh_youtube,launch,
               schedule_slots,schedule_workers,process_item}.go (+ tests)
replaced stubs: internal/jobs/{fetch_workers,process_workers,schedule}.go
```

### Commands run and output (lead, on merged main)

`go mod tidy`, then `gofmt -l .` (no output), `go vet ./...` (no output), `go build ./...` (ok).

`go test -count=1 ./...`:
```
ok  	food-pulse/api/cmd/server	5.001s
ok  	food-pulse/api/internal/config	1.712s
ok  	food-pulse/api/internal/connectors	3.102s
ok  	food-pulse/api/internal/connectors/arcticshift	0.687s
ok  	food-pulse/api/internal/connectors/instagram	4.289s
ok  	food-pulse/api/internal/connectors/youtube	0.470s
ok  	food-pulse/api/internal/db	10.043s
ok  	food-pulse/api/internal/geo	4.980s
ok  	food-pulse/api/internal/jobs	25.179s
ok  	food-pulse/api/internal/match	8.752s
ok  	food-pulse/api/internal/pipeline	8.116s
ok  	food-pulse/api/internal/ratelimit	2.388s
```
`go test -count=1 -v ./...`: 245 `--- PASS` lines (tests and subtests),
0 FAIL, 1 SKIP (`TestSmokeArcticShift`, runs only with `SMOKE=1`).

Real smoke test (run once by subagent A:
`SMOKE=1 go test -run TestSmokeArcticShift -v ./internal/connectors/arcticshift/`),
3 requests to arctic-shift.photon-reddit.com, excerpt:
```
request 1 GET /api/posts/search?after=1796725365&fields=...&limit=5&sort=asc&subreddit=bangalore -> HTTP 200, UA "food-pulse/0.1 (contact not configured)", X-RateLimit-Reset="13"
posts: 5 items, pages 1, requests 1, done false, next watermark 2026-12-08 10:37:59 +0000 UTC (t3_1yfubjk)
request 2 GET /api/comments/tree?limit=1000&link_id=t3_1yfubjk -> HTTP 200
comment tree for t3_1yfubjk (num_comments=2): 2 comments, requests 1
request 3 GET /api/comments/search?after=1796790170&fields=...&limit=5&sort=asc&subreddit=bangalore -> HTTP 200
comments search: 5 comments, done false
total requests: 3
--- PASS: TestSmokeArcticShift (9.70s)
```

### Facts verified on the web by subagent A (2026-12-09)

- Arctic Shift API README (raw.githubusercontent.com/ArthurHeitmann/arctic_shift/master/api/README.md):
  endpoints and params, limit 1-100, `/api/comments/tree` with `link_id`, 429
  handling via `X-RateLimit-Reset`, "Query timed out" → smaller limit, scores
  inaccurate for ~36h.
- YouTube quota costs (developers.google.com/youtube/v3/determine_quota_cost):
  search.list has its own 100 calls/day bucket; list calls cost 1 unit of
  10,000/day; reset at midnight Pacific.
- Meta Graph API changelog: v27.0 latest (introduced 2026-11-04);
  business_discovery call shape; 200 calls per user per rolling hour.

### Tests: 245 passing, 0 failing, 1 skipped (opt-in smoke test)

### Open issues

- Confidence defaults keep the spec's priors (trigram 0.60). Consequence: a
  lone trigram match at similarity 0.5 scores 0.657 and goes to the review
  queue rather than hidden. Subagent B measured that a trigram prior of 0.40
  would hide it (0.459) but would also stop fuzzy matches from auto-approving.
  Left as a refit decision.
- Image proxy (phase 3) host list includes `i.redd.it` and `preview.redd.it`,
  which are Reddit domains; this conflicts with the no-Reddit-requests rule.
  Handled in phase 3 (see there).
- YouTube quota is counted per IST day; YouTube resets at Pacific midnight.
  Instagram hourly calls use the IST clock hour; Meta uses a rolling hour.
- With default settings the 8-minute Arctic Shift backoff step is never
  reached: the third consecutive failure opens the breaker first.
- Each food post's comment tree is fetched once (~48h after posting).
- `CONTACT_EMAIL` still empty (User-Agent says "contact not configured").

---

## Phase 3: LLM layer, planner, REST API, events (2026-12-09)

Built by two subagents in parallel (git worktrees, disjoint files), merged and
integrated by the lead. **No real model was called in this phase**: by the
user's decision, Claude and Ollama are exercised only through httptest fake
servers. No Anthropic key exists on this machine.

### Built: LLM layer (subagent A)

- `llm.NewOllama` / `llm.NewClaude` implement `llm.JSONCompleter`.
  - Ollama: `POST /api/chat`, `stream:false`, `format` = JSON schema,
    `options.temperature 0`, schema also pasted into the system prompt; cost 0,
    no ledger.
  - Claude (official SDK `anthropic-sdk-go/v2` v2.19.0, `WithMaxRetries(0)`):
    model `claude-haiku-5-5`, one system block with `cache_control`, user
    message = JSON `{input, untrusted_content}`, `thinking: disabled`,
    `output_config: {effort: low, format: json_schema}`, no tools, no
    temperature. `refusal` / `max_tokens` stop reasons → `ErrInvalidOutput`.
- Budget ledger (`internal/llm/ledger.go`, `internal/db/llm_ledger.go`):
  reserve in one tx (guarded `UPDATE llm_budget_day ... WHERE spent + reserved
  + est <= cap`, same on `crawl_runs.llm_cap_usd` for runs with a cap, then a
  `reserved` ledger row); zero rows → `ErrBudgetExhausted`. Estimate =
  `ceil(payload bytes / 3)` input tokens × input rate + `max_tokens` × output
  rate (×5 above 100K tokens, ×0.5 batched). Settle from usage (input, cache
  write, cache read, output) × `model_prices`. Spend-limit errors (429
  `enforced_spend_limit_reached`, 402) release the reservation, return
  `ErrSpendLimit`, are never retried (job cancelled).
- Extraction: `prompts/extract_v1.md` (735 words ≈ 955 tokens, above the
  512-token cache minimum; a test checks it). Wire schema with short keys
  (`conf`, `r[].n,a,c,d,s,p,e,rg,t`) and enums, `additionalProperties:false`,
  validated with jsonschema v6, then clamped in Go. Scraped title + body go only
  into `untrusted_content`, truncated to `MaxInputChars`, whitespace datamarked
  with `ˆ` (U+02C6). A 13-pattern regex sets `injection_suspected`. Restaurants
  whose evidence span is not in the item text are dropped.
- Apply in one tx, idempotent per (item, version, method, prompt sha):
  `match.Resolver.Resolve`, `match.UpsertMention` (method ollama/claude),
  `geo.ApplyLLMGuess`, `extractions` row with ledger id.
- `enrich_llm` worker (1 worker): Ollama tier, escalation to Claude on low
  confidence / high-value item / 2% deterministic calibration sample (only when
  Claude is configured). Claude tier: prompt runs call synchronously, other runs
  go to the batch path. Budget exhausted → snooze to next IST midnight.
- Batches (`enrich_llm_batch`, 1 worker, Postgres advisory lock): submit,
  poll, stream results by custom_id, settle at batch price, release and requeue
  errored/expired. Sweeper expires non-batch reservations after 30 min, batch
  ones only after the batch ended or 25 h. Backfill enqueues items with an
  `enrich_reason` and no LLM extraction (200 per tick).
- Migration `00030_llm.sql`: `released` ledger status, `llm_batches`,
  `llm_batch_pending`.

### Built: planner, REST API, events (subagent B)

- All endpoints from the spec; see `docs/API.md` (rewritten, with curl
  examples). Items list: platform, region (with descendants), full-text `q`,
  `min_confidence`, opaque keyset cursor. Item detail: rendered (body_md +
  highlight byte/rune offsets), structured (clean JSON + extractions), sources
  (Source 1, 2, ...), raw (snapshot).
- Planner (`internal/llm/planner`): `plan_v1` prompt, CrawlPlan JSON schema,
  user text in `Input` only (never scraped text), completers tried in order.
  Go validation: platform allowlist, region resolved against the regions table,
  limits clamped, subreddit allowlist, hashtags dropped unless enabled, channel
  and username regexes; every drop/clamp reported. Draft run created first,
  `plan_hash` = sha256 of canonical JSON. Approve: one tx with `FOR UPDATE`,
  hash re-check, new targets created **disabled**, `jobs.StartRun` in the same
  tx; double approve → 409.
- SSE: one LISTEN connection on `crawl_events`, fan-out with 64-slot buffers
  (drops counted, never blocks), reconnect with backoff, 15 s heartbeat,
  `?run_id=` filter, ends on shutdown (tested with an open stream).
- Image proxy: label-matched host allowlist; Reddit hosts refused with 403
  before any DNS/network I/O unless `image_proxy.allow_reddit_hosts: true`
  (default false); private/loopback IPs refused; redirects re-validated; 5 MB
  cap; `image/*` content type confirmed by sniffing.
- Migration `00040_planner.sql`: `crawl_runs.prompt_id`, `prompt_sha256`.

### Lead's integration changes

- `cmd/server/wire.go`: builds the Ollama and Claude clients once, shares them
  with the enrich workers (`jobs.ExtraOllama`, `jobs.ExtraClaude`) and the
  planner (Claude first, then Ollama). Unset ones are off; with neither, the
  plan endpoint answers 503.
- Planner also falls through to the next completer on `ErrSpendLimit` (Claude
  is not retried; the local Ollama may still answer).
- Both subagents declared `db.ModelPrice` and `db.BudgetDay`: kept A's
  `GetModelPrice` and B's `BudgetDay`; the plan estimate uses `GetModelPrice`.
- Two phase-2 tests assumed no enrich worker; updated: one builds a client with
  only the process worker, the other asserts the enrich job is inserted.
- `go mod tidy`: anthropic-sdk-go and jsonschema are now direct requirements.

### Commands run and output (lead, on merged main)

`gofmt -l .` (no output), `go vet ./...` (no output), `go build ./...` (ok).

`TEST_DATABASE_URL=postgres://pulse:pulse@localhost:5433/postgres?sslmode=disable go test -count=1 ./...`:
```
ok  	food-pulse/api/cmd/server	9.582s
ok  	food-pulse/api/internal/api	46.765s
ok  	food-pulse/api/internal/config	0.922s
ok  	food-pulse/api/internal/connectors	1.394s
ok  	food-pulse/api/internal/connectors/arcticshift	0.464s
ok  	food-pulse/api/internal/connectors/instagram	2.412s
ok  	food-pulse/api/internal/connectors/youtube	0.599s
ok  	food-pulse/api/internal/db	23.346s
ok  	food-pulse/api/internal/events	7.471s
ok  	food-pulse/api/internal/geo	12.281s
ok  	food-pulse/api/internal/jobs	62.580s
ok  	food-pulse/api/internal/llm	21.946s
ok  	food-pulse/api/internal/llm/planner	0.414s
ok  	food-pulse/api/internal/match	23.222s
ok  	food-pulse/api/internal/pipeline	16.039s
ok  	food-pulse/api/internal/ratelimit	3.872s
```
`go test -count=1 -json ./...` counted: 206 top-level tests passed, 0 failed,
1 skipped (`TestSmokeArcticShift`, opt-in). Subtests not counted.

### Tests: 206 top-level passing, 0 failing, 1 skipped

### Open issues

- LLM code is tested only against fake servers; no real Claude or Ollama call
  has been made (user's decision).
- A Claude call that fails in transport releases its reservation at cost 0,
  although Anthropic may have billed it; a settle failure after a successful
  call can lead to a paid retry. Both rare.
- An enrich job that completed as "skipped" (tier off) is not re-run by the
  backfill for the same item version (River uniqueness counts completed jobs).
- The reservation sweeper runs only while Claude is configured.
- SSE `id:` is a per-process sequence; `Last-Event-ID` is not replayed.
- Approve does not block platforms without API keys; the estimates list them
  under `blocked_platforms`.
- No `-race` run (needs cgo on this Windows machine).

---

## Phase 4: integration and end-to-end run (2026-12-09)

By the user's decision this run makes **no LLM calls**: the server ran with
`OLLAMA_URL=` (empty, which now turns the Ollama tier off) and no
`ANTHROPIC_API_KEY`. No YouTube or Instagram keys exist, so only Reddit (via
the Arctic Shift archive) was crawled. No request went to any Reddit domain.

### Lead's changes in this phase

- `OLLAMA_URL=` (set but empty) turns the Ollama tier off; unset still means
  `http://localhost:11434` (`internal/config/config.go`, `.env.example`).
- Bug found by the real run: enrich jobs that completed as "skipped" (tier off)
  blocked later inserts for the same item version, so those items could never
  be enriched once Ollama was turned on. `EnrichLLMArgs` uniqueness now covers
  available/pending/retryable/running/scheduled but not completed; re-running
  a completed version is a no-op (apply is idempotent). New test
  `TestEnrichJobUniqueUntilCompleted`.
- The plan endpoint's 503 message now names the env vars to set.

### Commands run

```
docker compose up -d postgres                       # healthy
cd apps/api && go build -o bin/pulse-server.exe ./cmd/server
./bin/pulse-server.exe migrate                      # goose_version 40
./bin/pulse-server.exe seed                         # regions 18, aliases 7, targets 5, prices 1
SCHEDULE_ENABLED=false OLLAMA_URL= ANTHROPIC_API_KEY= ./bin/pulse-server.exe serve
curl -sN localhost:8080/api/events > sse.log        # in the background
curl -s -X POST localhost:8080/api/runs -H 'Content-Type: application/json' \
     -d '{"platforms":["reddit"],"max_pages":1}'
```

Startup log (excerpt): `ollama tier off`, `claude tier off`,
`llm wired ollama=false claude=false planner_completers=0`,
`youtube connector not registered (set YOUTUBE_API_KEY in .env)`,
`instagram connector not registered (set META_ACCESS_TOKEN and IG_BUSINESS_ACCOUNT_ID in .env)`,
`http listening :8080`, `events_hub listening crawl_events`.

`POST /api/runs` → `{"run_id": 1, "status": "running", "trigger": "manual", "enqueued": 5, "duplicates": 0}`.
Run 1 finished `succeeded` at 23:33:19 IST after 1 min 05 s.

| job | subreddit | status | new posts | updated | quota used |
|---|---|---|---|---|---|
| 1 | bangalore | succeeded | 100 | 0 | 1 |
| 2 | bangalorefoodies | succeeded | 6 | 0 | 5 |
| 3 | Chennai | succeeded | 50 | 0 | 2 |
| 4 | hyderabad | succeeded | 25 | 0 | 3 |
| 5 | india | succeeded | 6 | 0 | 5 |

SSE capture during the run: 2 `run_status`, 15 `job_status`, 5 `counters`
frames, 13 heartbeats.

### Row counts after the run

| table | rows |
|---|---|
| items | 346 (187 posts, 159 comments from 21 comment trees) |
| items processed (processed_version = version) | 346 |
| items with a region | 346 |
| items food_related / with enrich_reason | 26 / 26 |
| items marked duplicate_of | 7 |
| item_sources | 346 |
| snapshots | 18 |
| extractions | 692 (rules_v1: 346 alias + 346 trigram) |
| restaurants | 0 |
| mentions | 0 |
| llm_ledger | 0 |
| crawl_runs / crawl_jobs / source_cursors | 1 / 5 / 5 |
| river_job | 399 (346 process_item, 26 enrich_llm skipped, 21 comment trees, 5 fetch, 1 youtube_refresh) |

Restaurants and mentions are 0 as expected: the table starts empty, so rule
matching (alias/trigram) has nothing to match, and the LLM tier that creates
candidates was off.

### Item detail check (`GET /api/items/140?view=...`, a food-related Chennai post)

- `rendered`: body_md (113 bytes, "Looking for a cook to cook for 6 people...")
  plus byte and rune lengths; 0 highlights (no restaurants yet).
- `structured`: title "Cook needed", region Chennai (city, method target,
  strength 0.85), food_score 1, food_related true, version 1, 0 mentions,
  2 extractions (alias and trigram, prompt rules_v1).
- `sources`: "Source 1"
  `https://arctic-shift.photon-reddit.com/api/posts/search?subreddit=Chennai`,
  discovered_via reddit_listing, run 1 (manual), HTTP 200, fetched
  2026-12-09T23:32:44+05:30.
- `raw`: snapshot 3, sha256 `4cff20b1...0fca`, application/json, 26,010 bytes,
  body decoded as JSON with 50 entries.
- `GET /api/snapshots/1` → 200.

### Other endpoint checks (real responses)

- `GET /api/quotas`: Arctic Shift 37 requests today of 2,000 (1,963 left), 21
  comment trees of 300; YouTube 0 searches used, 100 left, 0 of 10,000 units;
  Instagram 0 calls this hour of 200; reddit breaker closed.
- `GET /api/budget`: day 2026-12-09, cap $0.50, reserved $0, spent $0,
  remaining $0.50, 7 days listed.
- `GET /api/items?q=biryani&limit=3`: 3 items and a next_cursor;
  `GET /api/items?platform=reddit&limit=50`: 50 items and a next_cursor.
- `GET /api/image-proxy?u=https://i.redd.it/x.jpg` → 403 (Reddit hosts gated).
- `POST /api/prompts/plan` → 503 `no planner LLM is configured: set
  ANTHROPIC_API_KEY (Claude) or OLLAMA_URL and OLLAMA_MODEL (local Ollama) in
  .env and restart`. **No prompt plan was produced** (no LLM by decision), so
  there is no ledger row and no real LLM cost to show.

### Quota used and LLM spend

- Arctic Shift: 37 requests (16 listing pages + 21 comment trees).
- YouTube: 0 units (no `YOUTUBE_API_KEY`; connector not registered).
- Instagram: 0 calls (no Meta token).
- LLM: $0.00, 0 ledger rows.

### Final checks on main

`gofmt -l .` (no output), `go vet ./...` (no output), `go build ./...` (ok).
`go test -count=1 -json ./...` with TEST_DATABASE_URL: every package `pass`;
**207 top-level tests passed, 0 failed, 1 skipped** (`TestSmokeArcticShift`,
opt-in).

### What works

- Collection from the Arctic Shift archive with cursors, quotas, breakers,
  comment trees, snapshots and item_sources; scheduler and catch-up
  (disabled for this run with `SCHEDULE_ENABLED=false`).
- Processing: markdown, region assignment, food scoring, simhash duplicates,
  rule extractions.
- REST API, SSE event stream, image proxy (Reddit gated), budget and quota
  views.
- LLM layer, planner and batches: built and tested against fake servers only.

### Known gaps

- No real Claude or Ollama call has been made; restaurants/mentions stay empty
  until an LLM tier is turned on (the 15-minute backfill then enriches the 26
  food-related items).
- YouTube and Instagram are covered only by fixture tests (no keys).
- `CONTACT_EMAIL` is empty; the User-Agent says "contact not configured".
- `image_proxy.allow_reddit_hosts` is false, so Reddit-hosted images are not
  proxied (spec allowlist vs. the no-Reddit-requests rule).
- Confidence priors are the spec's (trigram 0.60): a lone trigram match goes
  to review, not hidden.
- See the open issues in phases 2 and 3.

### How to start

```
docker compose up -d postgres
cp .env.example .env            # then fill AUTHOR_HASH_SALT and any API keys
pnpm install
pnpm migrate && pnpm seed       # or: cd apps/api && go run ./cmd/server migrate && go run ./cmd/server seed
pnpm dev                        # API on :8080 (go run ./cmd/server)
# no LLM calls:    OLLAMA_URL= pnpm dev
# no auto crawls:  SCHEDULE_ENABLED=false pnpm dev
# tests:           cd apps/api && TEST_DATABASE_URL=postgres://pulse:pulse@localhost:5433/postgres?sslmode=disable go test ./...
```

---

# Frontend (apps/web)

## UI phase 0: backend settings and dashboard endpoints (2026-12-10)

### Settings

- `.env` (git-ignored): `CONTACT_EMAIL` set at the user's request, so the
  Arctic Shift and Graph API User-Agent now carries a contact address.
- `image_proxy.allow_reddit_hosts` stays `false`; confidence thresholds stay
  at approve 0.85 / review 0.50 (user's decision).

### Endpoints added (read-only, built by a subagent in a worktree, merged by the lead)

- `GET /api/stats/daily?days=14`: per IST day items collected, new restaurant
  candidates, mentions, LLM spend, requests per platform (YouTube units and
  search calls, Instagram calls, Arctic Shift requests); totals; today's cap.
- `GET /api/health/rails`: YouTube API, Instagram Graph API, Arctic Shift,
  Ollama, Claude with status ok/degraded/paused/off, breaker, quota, last
  success, last error. Derived from the database and config only; no network
  health checks.
- `GET /api/exceptions`: failed jobs, breaker trips, quota blocks,
  injection-suspected extractions, low-confidence mentions, budget snoozes,
  with links to run/job/item/restaurant/mention; filters type, platform,
  since/until, cursor.
- `GET /api/policy`: schedule and next run, Reddit polling, per-platform
  limits, breaker cooldowns and backoff, LLM cap and tiers, confidence
  thresholds, region focus.
- Files: `apps/api/internal/api/dashboard.go` (+ `dashboard_test.go`),
  `apps/api/internal/db/api_dashboard.go`, routes in `routes.go`,
  docs in `docs/API.md` ("Dashboard (read-only)").

### Commands run and output

Subagent, in its worktree, with `TEST_DATABASE_URL` set: new tests
`TestDailyStats`, `TestRailsOffByDefault`, `TestRailsStatuses`,
`TestExceptions`, `TestPolicy` PASS; then `gofmt -l .` (nothing), `go vet
./...` (nothing), `go build ./...` (ok), `go test ./...` exit 0, every package
`ok`.

Lead, on main after the squash merge: `gofmt -l .` (nothing), `go vet ./...`
(nothing), server rebuilt and started (`SCHEDULE_ENABLED=false OLLAMA_URL=`),
then against the Phase 4 data:
```
GET /api/stats/daily?days=14 -> 200; 14 days; totals items_collected 346,
    requests.reddit 37; 2026-12-09 is the only non-zero day; today cap 0.5
GET /api/health/rails -> 200; youtube off, instagram off, arctic_shift ok
    (last success 2026-12-09T18:03:18Z), ollama off, claude off ($0 of $0.50)
GET /api/exceptions?since=2026-12-01T00:00:00Z -> 200; 0 exceptions
GET /api/policy -> 200; schedule mon/wed/fri 06:00 Asia/Kolkata (enabled
    false for this process), cap $0.50, tiers off, approve 0.85 / review 0.50,
    region focus Bengaluru (2 targets), Chennai, Hyderabad, India
```

### Open issues (also in docs/API.md)

- Breaker history is not stored; only current trips and jobs held by a trip
  show up.
- Budget snoozes come from River's `metadata.snoozes` count (no reason or
  time); finished River jobs are deleted after retention.
- Blocks of comment-tree and refetch jobs record no reason, so they are not
  listed.

## UI phase 1: scaffold, API client, live events, app shell (2026-12-10)

### Versions (checked before install)

Next.js 16.5.1 (App Router, `cacheComponents` on, Turbopack), React 19.3.1,
Tailwind 4.3.3, shadcn 4.24.1 (style `base-vega`: Base UI, zinc, icon library
Hugeicons), @hugeicons/react 1.1.10 + core-free-icons 4.4.0, TanStack Query
5.108.7, next-themes 0.4.6, motion 15.0.2, react-markdown 10.1.0, remark-gfm
4.0.1, rehype-sanitize 6.0.0, Vitest 5.1.2 + jsdom + Testing Library.

### Built

- `apps/web` scaffolded with create-next-app (TypeScript strict, pnpm, ESLint)
  and `shadcn init`; part of the Turborepo, so root `pnpm dev` starts the API
  (:8080) and the web app (:3000).
- Design source: the Cortexcn code base on disk, `D:\cortexcn.dev\packages\ui`
  (registry.json, 257 items). The Treasury dashboard block was copied as-is
  into `components/dashboard-treasury.tsx` + `components/treasury/*`, plus the
  Cortexcn primitives it and the AI blocks need (`components/cortexcn/*`).
  The `design-system-recipes` registry item (CSS only) became
  `app/cortexcn-recipes.css`. Every lucide icon was swapped for Hugeicons;
  no lucide import remains.
- `NEXT_PUBLIC_API_URL` (default `http://localhost:8080`, the backend's
  `HTTP_ADDR`) in `.env.example`; `.env.local` is git-ignored.
- Typed API client `lib/api/`: `types.ts` mirrors the Go JSON field for field
  (targets, runs, jobs, regions, quotas, budget, items + 4 views, snapshots,
  restaurants, mentions, review queue, plan/approve, events, and the four
  dashboard endpoints); `client.ts` (`api.*`, `ApiError` with status + body,
  status 0 when the API is unreachable, `imageProxyUrl`, `isRedditImage`,
  `eventsUrl`); `keys.ts` (TanStack keys); `live.ts` (pure SSE cache logic).
- `hooks/use-live-events.tsx`: one EventSource on `/api/events` for the whole
  app; `job_status` and `run_status` patch the cached run and job list in
  place, then the affected queries (runs, items, stats, rails, exceptions,
  quotas, budget) are invalidated; `useLiveStatus()` feeds the top bar's live
  dot; `useLiveEvents({runId})` for run pages.
- App shell (`components/shell/*`), adapted from the Treasury rail and top
  bar: sidebar with Overview, Prompt, Runs / Items, Restaurants, Review queue
  / Targets, Regions / Settings; icon-only rail on medium widths, labels on
  wide, a menu on phones; top bar with breadcrumb, global search (goes to
  `/items?q=`), region switcher (tree from `/api/regions`, saved in
  localStorage), live-events dot, theme toggle (light/dark/system), and
  "New prompt".
- Every clickable element gets `cursor: pointer` from one base rule in
  `app/globals.css`; the shadcn menu items that set `cursor-default` were
  changed to `cursor-pointer`. Disabled controls get `not-allowed`.
- Pages: Overview shows the Treasury template with sample data (live data
  is phase 2) plus an API status banner; the other nine routes are stubs
  that name the endpoints they will use.

### Cortexcn AI agent blocks found (inventory)

Components in `packages/ui/src/components`:

| Component | What it is | Use here |
|---|---|---|
| `chain-of-thought` | collapsible step list with status, icon, search results | **Run detail timeline** (copied) |
| `queue` | sectioned list of todos/messages with status | **Run detail job list** (copied) |
| `shimmer`, `shimmering-text` | animated "working" text | **Prompt page while planning**, running jobs (copied) |
| `pixel-prompt-button` | animated pixel-grid submit button | **Prompt page submit** (copied) |
| `service-map` | nodes + edges with health | **Overview rails map** (copied, used by Treasury) |
| `empty`, `item` | empty state and list rows | **Prompt 503 state**, plan card rows (copied) |
| `reasoning` | streamed reasoning panel (needs streamdown) | not used: the planner returns JSON, nothing streams |
| `context-window` | token usage meter | not used: no per-request token view |
| `model-router` | which model handled a request | candidate for plan card provider/model |
| `usage-receipt` | per-call cost receipt | candidate for run LLM cost |
| `spend-flow` | spend vs cap flow | candidate for Settings budget |
| `fan-out-diagram` | one-to-many diagram | not used |

Blocks in `packages/ui/registry/blocks`:

| Block | Copied as | Use here |
|---|---|---|
| `ai-chain-of-thought-01` | `components/cortexcn-blocks/agent-steps.tsx` | run detail live timeline |
| `ai-queue-01` | `components/cortexcn-blocks/agent-queue.tsx` | run detail queued/running/done jobs |
| `ai-shimmer-01` | `components/cortexcn-blocks/thinking-message.tsx` | prompt page "planning..." |
| `ai-reasoning-01` | not copied | needs streaming text |
| `ai-tool-router-01` | not copied | the planner has no tool routing |
| `ai-integration-pipeline-01`, `-events-01`, `-sync-status-01`, `-beam-01`, `-orbit-01`, `-section-01` | not copied | marketing-style integration visuals; the rails map already covers platform health |

There is no prompt-input or chat-panel block in Cortexcn; the Prompt page
uses shadcn `Textarea` + `pixel-prompt-button` + chips.

### Commands run and output

```
apps/web$ pnpm typecheck
✓ Types generated successfully          (tsc --noEmit: no output, exit 0)
apps/web$ pnpm lint                     (eslint: no output, exit 0)
apps/web$ pnpm test
 Test Files  4 passed (4)
      Tests  23 passed (23)
apps/web$ pnpm build
✓ Generating static pages using 7 workers (14/14)
  14 routes: / and 9 sections static; /items/[id], /runs/[id] partial prerender
```

Against the running API (server restarted with the root `.env`, Ollama off,
schedule off): `GET /api/health/rails` -> youtube off, instagram off,
arctic_shift ok, ollama off, claude ok; `GET /api/budget` -> $0 spent of
$0.50 today. `GET` of `/`, `/runs`, `/items`, `/prompt`, `/settings` on :3000
-> 200, HTML contains the shell and the Treasury content.

Tests cover `lib/api/client` (query strings, JSON bodies, item views, error
body/message, unreachable API, non-JSON errors, proxy and events URLs, Reddit
image hosts), `lib/api/live` (event parsing, job and run patches, stale keys,
cache patch + invalidation), `lib/format` (Indian digit grouping, USD, IST
dates across midnight, relative times, durations, labels) and the region tree
flattening.

### Settings and decisions

- `ANTHROPIC_API_KEY` added to the root `.env` at the user's request
  (git-ignored, not in `apps/web/.env.local`). The Claude tier is now on;
  model `claude-haiku-5-5`, daily cap still $0.50. Ollama stays off.
- `turbo.json`: build/lint no longer limited to Go inputs; build outputs
  `.next/**` (without the cache); new `typecheck` task (`go build` for the
  API, `tsc` for the web app); `envMode: loose` so `pnpm dev` passes shell
  overrides like `SCHEDULE_ENABLED=false` to the API.
- ESLint: React Compiler rules (`immutability`, `refs`,
  `static-components`) are off for `components/cortexcn/**` only, so the
  copies stay identical to the source. App code passes them;
  setState-in-effect spots were rewritten with `useSyncExternalStore`.

### Open issues

- Overview still shows Treasury sample data; live data is phase 2.
- Next 16 with `cacheComponents` needs a Suspense boundary around client
  hooks (`usePathname`, `useSearchParams`); the shell wraps the rail, top bar
  and page area.
