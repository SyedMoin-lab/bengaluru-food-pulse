# Food Pulse API

Base URL: `http://localhost:8080` (`HTTP_ADDR`). Every response except the SSE
stream and the image proxy is JSON (`application/json; charset=utf-8`).

## Conventions

- **CORS**: only `http://localhost:3000` gets `Access-Control-Allow-Origin`.
  Allowed methods `GET, POST, PATCH, OPTIONS`; allowed headers `Content-Type,
  Last-Event-ID`; preflight (`OPTIONS`) answers `204`.
- **Errors**: `{"error": "message"}`.
  - `400` malformed JSON body, unknown body field, bad path id.
  - `404` the row does not exist.
  - `409` state conflict (approve a non-draft run, merge an already merged
    restaurant).
  - `422` validation failed:
    `{"error": "validation failed", "details": [{"field": "...", "message": "..."}]}`.
  - `502` an upstream (LLM, image host) failed; `503` a dependency is not
    available (job queue, event hub, planner LLM, LLM budget).
- **Bodies**: JSON, at most 1 MiB, unknown fields rejected (`400`).
- **Pagination**: items use an opaque keyset `cursor`; runs use `before_id`;
  restaurants, mentions and the review queue use `limit` + `offset`
  (`limit` 1-200, default 50). A `next_*` field is `null` on the last page.
- **Time**: timestamps are RFC 3339 UTC. "Day" means the IST calendar day
  (`Asia/Kolkata`).

## Endpoint index

| Method | Path | Success | Errors |
|---|---|---|---|
| GET | `/health` | 200 | 503 |
| GET | `/api/targets` | 200 | 422 |
| POST | `/api/targets` | 201 created, 200 existed | 400, 422 |
| PATCH | `/api/targets/{id}` | 200 | 400, 404, 422 |
| POST | `/api/runs` | 202 | 400, 422, 503 |
| GET | `/api/runs` | 200 | 422 |
| GET | `/api/runs/{id}` | 200 | 400, 404 |
| GET | `/api/runs/{id}/jobs` | 200 | 400, 404 |
| GET | `/api/regions` | 200 | |
| GET | `/api/quotas` | 200 | |
| GET | `/api/budget` | 200 | |
| GET | `/api/stats/daily` | 200 | 422 |
| GET | `/api/health/rails` | 200 | |
| GET | `/api/exceptions` | 200 | 422 |
| GET | `/api/policy` | 200 | |
| GET | `/api/items` | 200 | 422 |
| GET | `/api/items/{id}` | 200 | 400, 404, 422 |
| GET | `/api/snapshots/{id}` | 200 | 400, 404 |
| GET | `/api/restaurants` | 200 | 422 |
| PATCH | `/api/restaurants/{id}` | 200 | 400, 404, 409, 422 |
| GET | `/api/mentions` | 200 | 422 |
| GET | `/api/review-queue` | 200 | 422 |
| GET | `/api/events` | 200 (stream) | 422, 503 |
| POST | `/api/prompts/plan` | 201 | 400, 422, 502, 503 |
| POST | `/api/prompts/{runId}/approve` | 202 | 400, 404, 409, 503 |
| GET | `/api/image-proxy` | 200 (image bytes) | 400, 403, 502 |

---

## Health

### GET /health

200 when Postgres answers, 503 (`status: "degraded"`) otherwise.

```bash
curl -s http://localhost:8080/health
```

```json
{"status":"ok","db":{"ok":true,"schema_version":40,"server_version":"16.15"},"time":"2026-12-09T09:18:37Z"}
```

## Targets

A target is one crawlable source: `youtube` (`channel`, `query`),
`instagram` (`ig_account`, `hashtag`) or `reddit` (`subreddit`).

Target object:

```json
{"id":1,"platform":"reddit","kind":"subreddit","value":"bangalore","region_id":3,"enabled":true,
 "cadence":"mwf","budget_items":200,"budget_pages":5,"created_at":"...","updated_at":"..."}
```

### GET /api/targets

Query: `platform` (youtube|instagram|reddit), `enabled=true` (enabled only).
Response: `{"targets": [Target]}`.

```bash
curl -s 'http://localhost:8080/api/targets?platform=reddit'
```

### POST /api/targets

Body: `{platform, kind, value, region_id?, enabled?, cadence?, budget_items?, budget_pages?}`.
`kind` must match the platform; `budget_items` 1-10000; `budget_pages` 1-100;
`region_id` must exist. Reddit values are normalized (`r/Bangalore` → `bangalore`).

`201 {"target": Target, "created": true}`; when `(platform, kind, value)`
already exists: `200 {"target": <existing>, "created": false}`.

```bash
curl -s -X POST http://localhost:8080/api/targets -H 'Content-Type: application/json' \
  -d '{"platform":"youtube","kind":"query","value":"best biryani koramangala","budget_pages":2}'
```

### PATCH /api/targets/{id}

Body (all optional): `{region_id (number, or null to clear), enabled, cadence, budget_items, budget_pages}`.
`200 {"target": Target}`.

```bash
curl -s -X PATCH http://localhost:8080/api/targets/7 -H 'Content-Type: application/json' -d '{"enabled":false}'
```

## Runs

Run object (`crawl_runs`):

```json
{"id":12,"trigger":"manual","user_prompt":null,"plan":null,"plan_hash":null,"estimates":{"targets":2,"purpose":"full"},
 "llm_cap_usd":null,"llm_reserved_usd":0,"llm_spent_usd":0,"status":"running","stats":{"purpose":"full"},
 "created_at":"...","approved_at":null,"started_at":"...","finished_at":null}
```

`trigger`: schedule | manual | catchup | prompt. `status`: draft | queued |
running | succeeded | partial | failed | cancelled.

### POST /api/runs ("Run now")

Body (optional, may be empty): `{platforms?: [string], target_ids?: [int], max_pages?: int, max_items?: int}`.

- `platforms` must be in `planner.platform_allowlist` (422 otherwise); empty
  means every allowlisted platform.
- `target_ids` restricts the run; only **enabled** targets run.
- `max_pages` / `max_items` are clamped to `planner.max_pages_per_target` /
  `planner.max_items_per_target` (0 = each target's own budget); negative → 422.
- Runs the same code path as the scheduler (`jobs.LaunchRun`, trigger
  `manual`): run row, crawl_jobs and River jobs in one transaction. A target
  already fetched this clock hour becomes a `skipped` job (a duplicate).

`202 {"run": Run, "enqueued": n, "duplicates": n, "clamped": {"max_pages": 3}}`;
`503` when the job queue is not available.

```bash
curl -s -X POST http://localhost:8080/api/runs -H 'Content-Type: application/json' \
  -d '{"platforms":["reddit"],"max_pages":2}'
```

### GET /api/runs

Query: `limit` (1-200, default 50), `before_id` (keyset: runs with a smaller id).
`200 {"runs": [Run], "next_before_id": 41 | null}` (newest first).

```bash
curl -s 'http://localhost:8080/api/runs?limit=20'
```

### GET /api/runs/{id}

`200 {"run": Run, "purpose": "full|reddit_poll", "prompt_id": "plan_v1"|null, "prompt_sha256": "..."|null, "job_counts": {"queued": 1, "skipped": 1}}`.

```bash
curl -s http://localhost:8080/api/runs/12
```

### GET /api/runs/{id}/jobs

`200 {"run_id": 12, "jobs": [CrawlJob]}` where CrawlJob is
`{id, run_id, target_id, river_job_id, status, attempts, items_new, items_updated, quota_used, error, created_at, started_at, finished_at}`.
Job `status`: queued | running | snoozed | succeeded | failed | skipped | cancelled.

```bash
curl -s http://localhost:8080/api/runs/12/jobs
```

## Regions, quotas, budget

### GET /api/regions

`200 {"regions": [Region]}`: the tree rooted at India. Region:
`{id, level, parent_id, name, lat, lon, pincode_prefixes, aliases, children?}`;
`level`: country | state | district | city | locality.

```bash
curl -s http://localhost:8080/api/regions
```

### GET /api/quotas

Today's (IST) usage against every cap (`ratelimit.Status`), plus breaker state per platform.

```json
{"day":"2026-12-09","hour":22,
 "youtube":{"search_calls_used":3,"search_calls_cap":100,"search_calls_left":97,"units_used":340,"units_cap":10000,"units_left":9660},
 "instagram":{"calls_this_hour":4,"calls_per_hour":200,"calls_left_this_hour":196,"calls_today":30},
 "arctic_shift":{"requests_today":120,"daily_cap":2000,"requests_left":1880,"comment_trees_today":10,"comment_trees_cap":200},
 "breakers":[{"platform":"reddit","state":"closed","effective_state":"closed","blocked":false}],
 "configured":{"reddit":true,"youtube":false,"instagram":false},
 "metrics":[{"platform":"youtube","metric":"units","used":340}]}
```

```bash
curl -s http://localhost:8080/api/quotas
```

### GET /api/budget

Today's LLM budget (`llm_budget_day`; when there is no row yet the cap is
`LLM_DAILY_CAP_USD` and spend is 0) and the last 7 IST days, oldest first,
zero-filled.

```json
{"day":"2026-12-09","cap_usd":0.5,"reserved_usd":0.01,"spent_usd":0.12,"remaining_usd":0.37,
 "last_7_days":[{"day":"2026-12-03","cap_usd":0.5,"reserved_usd":0,"spent_usd":0,"has_row":false}]}
```

```bash
curl -s http://localhost:8080/api/budget
```

## Items

### GET /api/items

Query:

| Param | Meaning |
|---|---|
| `platform` | youtube, instagram or reddit |
| `region` | region id; matches the region **and all its descendants** (recursive CTE) |
| `q` | full-text search: `websearch_to_tsquery('english', q)` on `items.tsv` (title weight A, body B); results ranked by `ts_rank_cd` |
| `min_confidence` | 0-1; only items with at least one mention at or above it |
| `include_duplicates` | `true` to include items with `duplicate_of` set (excluded by default) |
| `limit` | 1-200, default 50 |
| `cursor` | `next_cursor` from the previous page |

Deleted items are never listed. Order: rank (only when `q` is given) DESC,
`published_at DESC NULLS LAST`, `id DESC`.

**Cursor**: base64url (no padding) of `{"r": "<rank, 6 decimals>", "p": "<published_at RFC3339 | null>", "i": <id>}`,
the last row of the page. Treat it as opaque; a malformed cursor is a 422.
Pass the same filters with the cursor.

```json
{"items":[{"id":5,"platform":"reddit","kind":"post","external_id":"t3_abc","url":"https://...","title":"Best biryani",
  "snippet":"first 280 characters of body_text","author_hash":"...","published_at":"2026-12-01T10:00:00Z","metrics":{},
  "images":[],"region_id":7,"region_name":"Koramangala","food_score":0.8,"food_related":true,"duplicate_of":null,
  "mention_count":1,"max_confidence":0.9,"rank":"0.1"}],
 "next_cursor":"eyJyIjoiMCIsInAiOiIyMDI2LTEyLTAxVDEwOjAwOjAwWiIsImkiOjV9"}
```

```bash
curl -s 'http://localhost:8080/api/items?region=3&q=biryani&limit=20'
curl -s 'http://localhost:8080/api/items?cursor=eyJyIjoiMCIsInAiOm51bGwsImkiOjV9'
```

### GET /api/items/{id}?view=

`view` = `structured` (default) | `rendered` | `sources` | `raw`; anything else → 422.

**structured** → `{"view": "structured", "item": {...}}` with
`id, platform, kind, external_id, parent_item_id, title, url, author_hash, published_at, metrics, links, images,
region {id, name, level, method, strength} | null, food_score, food_related, version, duplicate_of, deleted_at,
first_seen_at, last_seen_at, mentions [Mention], extractions [{id, item_version, method, model, prompt_id,
prompt_version (= prompt_sha256), confidence, injection_suspected, output, created_at}]`.

**rendered** → `{"view": "rendered", "item_id", "title", "url", "body_md", "body_md_bytes", "body_md_runes", "highlights": [Span]}`.
Span (from `match.ItemHighlights`): `{kind: "restaurant"|"dish", text, start, end, start_rune, end_rune, restaurant_id?}`;
`start`/`end` are UTF-8 byte offsets into `body_md`, `start_rune`/`end_rune` are code-point offsets.

**sources** → `{"view": "sources", "item_id", "sources": [...]}` ordered by `first_seen_at`, each labelled
`"Source 1"`, `"Source 2"`, ...: `{label, id, source_url, discovered_via, query, run_id, run_trigger, job_id,
snapshot_id, fetched_at (snapshot fetched_at, else first_seen_at), http_status, seen_count, first_seen_at, last_seen_at}`.

**raw** → `{"view": "raw", "item_id", "snapshot": Snapshot}`: the snapshot of the most recently seen source
that has one; 404 `no snapshot recorded for this item` otherwise.

```bash
curl -s 'http://localhost:8080/api/items/5?view=rendered'
```

### GET /api/snapshots/{id}

Snapshot: `{id, sha256 (hex), url, mime, fetched_at, http_status, size_bytes, body_encoding, body}` where
`body_encoding` is `json` (body is the parsed JSON), `text` (valid UTF-8 string) or `base64`.

```bash
curl -s http://localhost:8080/api/snapshots/9
```

## Restaurants, mentions, review queue

Restaurant: `{id, name, name_norm, region_id, region_name, category, aliases, status, merged_into, confidence,
source_count, created_at, updated_at, similarity?}`; `status`: candidate | approved | rejected.

### GET /api/restaurants

Query: `region` (id, incl. descendants), `status`, `q` (normalized with `match.NormalizeName`, then trigram
`%` / substring match on `name_norm`, ordered by similarity), `include_merged=true` (merged rows are hidden by
default), `limit`, `offset`. `200 {"restaurants": [Restaurant], "next_offset": 50 | null}`.

```bash
curl -s 'http://localhost:8080/api/restaurants?region=3&q=meghana'
```

### PATCH /api/restaurants/{id}

Body: `{"action": "approve" | "reject"}` or `{"action": "merge", "into": <id>}`.

- approve / reject → `200 {"restaurant": Restaurant}`.
- merge (one transaction, both rows locked in id order): `merged_into = into`; every mention moves to `into`;
  where both had a mention of the same item the higher-confidence one is kept (unique `(restaurant_id, item_id)`);
  the target's aliases gain the merged name and aliases; `match.RefreshRestaurant` recomputes confidence and
  source_count of both. `200 {"restaurant": <target>, "merged_id", "mentions_moved", "mentions_dropped"}`.
  `422` merge into itself or missing `into`; `409` already merged, or the target is itself merged; `404` either id unknown.

```bash
curl -s -X PATCH http://localhost:8080/api/restaurants/14 -H 'Content-Type: application/json' -d '{"action":"merge","into":9}'
```

### GET /api/mentions

Query: `restaurant_id`, `item_id`, `method` (alias|trigram|ollama|claude|manual), `review_status`
(approved|review|hidden|rejected), `min_confidence`, `limit`, `offset`. Highest confidence first.

Mention: `{id, restaurant_id, restaurant_name, item_id, item_title, item_url, item_platform, dishes, sentiment,
price_hint, evidence_span, confidence, method, model, prompt_sha256, review_status, created_at, updated_at}`.
`200 {"mentions": [Mention], "next_offset"}`.

```bash
curl -s 'http://localhost:8080/api/mentions?restaurant_id=9&min_confidence=0.6'
```

### GET /api/review-queue

Mentions with `review_status = 'review'`, joined with restaurant name and item title/url, highest confidence
first. Query: `limit`, `offset`. `200 {"mentions": [Mention], "next_offset"}`.

```bash
curl -s http://localhost:8080/api/review-queue
```

## Live events (SSE)

### GET /api/events?run_id=

`text/event-stream`, `Cache-Control: no-cache`, `Connection: keep-alive`. Optional `run_id` keeps only events
of that run (422 if not a positive integer). 503 when the event hub is not running.

The server holds ONE dedicated Postgres connection (taken out of the pool) that `LISTEN`s on `crawl_events`
and fans every notification out to all open streams through buffered channels. A slow client never blocks
others: when its buffer (64 events) is full, events are dropped for that client and counted. The listener
reconnects with exponential backoff (1 s → 30 s). Streams end when the client disconnects or the server shuts
down (the hub stops as soon as HTTP shutdown starts, so shutdown never waits on an open stream).

Frames:

```
: connected

id: 17
event: job_status
data: {"type":"job_status","run_id":12,"job_id":40,"target_id":3,"platform":"reddit","status":"running","at":"2026-12-09T17:01:02Z"}

: heartbeat
```

- `id` is a per-process sequence number (not resumable across restarts; `Last-Event-ID` is allowed by CORS
  but not replayed).
- `event` is the event `type`; `data` is the JSON payload exactly as published (`events.Event`):
  `{type, run_id?, job_id?, target_id?, platform?, status?, items_new?, items_updated?, quota_used?, error?, data?, at}`.
- `: heartbeat` comment every 15 s.

Event types:

| type | when | notable fields |
|---|---|---|
| `run_status` | a run changes status | `run_id`, `status`, `data.enqueued`, `data.duplicates` |
| `job_status` | a crawl job is queued, skipped, running, snoozed, succeeded or failed | `run_id`, `job_id` (crawl_jobs.id), `target_id`, `platform`, `status`, `error` |
| `counters` | items stored by a fetch | `run_id`, `job_id`, `items_new`, `items_updated` |
| `quota` | quota consumed | `platform`, `quota_used`, `data` |
| `breaker` | a platform breaker opens, closes or stops | `platform`, `status`, `data` |
| `llm` | LLM spend / budget events | `run_id`, `data` |

```bash
curl -N 'http://localhost:8080/api/events?run_id=12'
```

## Prompt-driven runs

The planner turns a natural-language request into a crawl plan with an LLM. It never sees scraped text: the
request goes in the call's trusted `Input` (`{"user_request", "today"}`), `Untrusted` is empty, and the system
prompt is `prompts/plan_v1.md` plus server context (region names/levels/aliases, subreddit allowlist, hashtag
flag, limits). The completers are tried in order; one that reports the budget exhausted or not configured
falls through to the next.

### POST /api/prompts/plan

Body: `{"prompt": "..."}` (1-2000 characters, kept verbatim).

1. Creates the `crawl_runs` row first: trigger `prompt`, status `draft`, `user_prompt`,
   `llm_cap_usd = planner.run_cap_usd`, `prompt_id = plan_v1`, `prompt_sha256`.
2. Calls the planner with that run id (for the LLM ledger), `max_tokens = llm.plan_max_tokens`.
3. Validates the output: JSON schema (`additionalProperties: false`, all fields required, no numeric bounds),
   then the server's rules, recording every change in `validation`:
   - platforms outside `planner.platform_allowlist` dropped (none left → 422);
   - region resolved by name or alias (case-insensitive) against the regions table, preferring the stated
     level; a level mismatch is corrected; unknown → 422 listing every valid region;
   - `limits.max_pages` / `max_items` clamped to the per-target limits (≤ 0 → the limit);
   - `date_from` (YYYY-MM-DD, IST) must not be in the future (422); older than `planner.max_lookback` →
     clamped to the earliest allowed day;
   - subreddits normalized (strip `r/`, lowercase) and dropped unless in `planner.subreddit_allowlist`
     (case-insensitive);
   - hashtags dropped unless `instagram.hashtags_enabled`;
   - YouTube channel ids must match `^UC[A-Za-z0-9_-]{22}$`, Instagram usernames `^[A-Za-z0-9._]{1,30}$`;
   - queries capped at `planner.max_queries`, other kinds at `planner.max_targets_per_kind`;
   - entries for a platform not in `platforms` dropped; nothing crawlable left → 422.
4. Stores `plan`, `plan_hash` (sha256 hex of the plan's canonical JSON, keys sorted at every level),
   `estimates` and `stats.planner` / `stats.validation`.

`201`:

```json
{"run": {"id":31,"trigger":"prompt","status":"draft","...":"..."}, "plan_hash": "9f2c...",
 "plan": {"platforms":["reddit","youtube"],"region":{"id":7,"name":"Koramangala","level":"locality"},
          "queries":["best biryani koramangala"],"subreddits":["bangalore","bangalorefoodies"],
          "youtube_channels":[],"ig_accounts":[],"hashtags":[],"date_from":"2026-11-01",
          "limits":{"max_pages":3,"max_items":40}},
 "validation": {"dropped":[{"field":"subreddits","value":"wallstreetbets","reason":"not in the subreddit allowlist"}],
                "clamped":[{"field":"limits.max_pages","value":9,"to":3,"reason":"above the server limit of 3"}],
                "corrected":[]},
 "estimates": {"targets":3,"arctic_shift_requests":6,"youtube_search_calls":3,"youtube_units":300,"instagram_calls":0,
               "expected_items":120,"llm_model":"claude-haiku-5-5","llm_per_item_usd":0.00031,"llm_extraction_usd":0.0372,
               "planner_cost_usd":0.0021,"blocked_platforms":[{"platform":"youtube","reason":"YOUTUBE_API_KEY is not set"}],
               "assumed_input_tokens_per_item":2100,"assumed_output_tokens_per_item":200}}
```

Estimates are upper bounds (every target uses all its pages and items): Arctic Shift requests = subreddits ×
pages; YouTube units = 100 per `search.list` call (queries × pages) + 2 per channel page; Instagram calls =
accounts × pages + hashtags × (pages + 1); LLM = expected items × (assumed input tokens × input price + 200
output tokens × output price) from `model_prices` for `claude-haiku-5-5` (null when the row is missing);
planner cost = the planner call's settled `CostUSD`. `blocked_platforms` lists planned platforms that cannot
run now for missing keys.

Errors: `422` body validation, or the plan failed validation —
`{"error", "details": [{field, message}], "run_id", "validation"}`; the run is set `failed` with
`stats.stage = "validation"`, the problems and the model output. `503` no completer configured (no run is
created), or every completer was out of budget / not configured (run `failed`, `stats.stage = "planner"`).
`502` the LLM call failed otherwise (run `failed`).

```bash
curl -s -X POST http://localhost:8080/api/prompts/plan -H 'Content-Type: application/json' \
  -d '{"prompt":"Find biryani places people discuss in Koramangala since November"}'
```

### POST /api/prompts/{runId}/approve

Only for trigger `prompt` + status `draft`. In ONE transaction:

1. `SELECT ... FOR UPDATE` the run; anything but a draft prompt run → 409.
2. Recompute the hash of the stored plan; mismatch with `plan_hash` → 409 (draft a new plan).
3. Create or reuse a target for every planned subreddit (reddit/subreddit), query (youtube/query), channel
   (youtube/channel), account (instagram/ig_account) and hashtag (instagram/hashtag). New targets get the plan's
   region and limits and start **disabled** (`enabled=false`), so a prompt never adds sources to the
   Mon/Wed/Fri schedule by itself; existing targets are reused as they are.
4. Set `approved_at`, then `jobs.StartRun` creates the crawl_jobs and River fetch jobs (with the plan's
   `max_pages`, `max_items`, `date_from`) in the same transaction; the run becomes `running`.

`202 {"run": Run, "targets": [{"target": Target, "created": bool}], "enqueued": n, "duplicates": n}`.
A second approve → 409. 503 when the job queue is not available.

```bash
curl -s -X POST http://localhost:8080/api/prompts/31/approve
```

## Image proxy

### GET /api/image-proxy?u=<url>

Fetches a thumbnail so the browser never contacts the platform CDN directly.

- `u` must be an absolute `http`/`https` URL without credentials (400 or 403 otherwise).
- The host must equal an `image_proxy.allowed_host_suffixes` entry or end with `"." + entry`
  (label match: `scontent.cdninstagram.com` passes, `evilfbcdn.net` does not) → 403 otherwise.
  Defaults: `ytimg.com`, `cdninstagram.com`, `fbcdn.net`, `i.redd.it`, `preview.redd.it`.
- Reddit-owned hosts (`redd.it`, `reddit.com`, `redditmedia.com`, `redditstatic.com` and subdomains) are
  refused with 403 **before any DNS lookup or connection** unless `image_proxy.allow_reddit_hosts` is true
  (default false).
- The host is resolved and only public unicast addresses are dialled (loopback, private, link-local, CGNAT,
  multicast and reserved ranges refused → 403); the resolved IP is the one dialled. Environment proxies are
  ignored. Every redirect (at most 3) is re-validated with the same rules.
- 10 s timeout. At most `image_proxy.max_bytes` (5 MB) + 1 bytes are read; larger → 502.
- The upstream `Content-Type` must be `image/*` **and** `http.DetectContentType` must sniff an image (so SVG
  and HTML are refused) → 502 otherwise; non-200 upstream → 502.
- Response: the image bytes with `Content-Type`, upstream `Cache-Control` (default `public, max-age=86400`),
  `X-Content-Type-Options: nosniff`, `Content-Security-Policy: default-src 'none'`.

```bash
curl -s -o thumb.jpg 'http://localhost:8080/api/image-proxy?u=https%3A%2F%2Fi.ytimg.com%2Fvi%2FabcdEFGhijk%2Fhqdefault.jpg'
```

## Dashboard (read-only)

Four endpoints for the web dashboard. They only read Postgres and the loaded
config; none of them contacts YouTube, Meta, Arctic Shift, Ollama or Claude.
"Day" is the IST calendar day (`Asia/Kolkata`, `schedule.timezone`).

### GET /api/stats/daily?days=

`days`: integer, default 14, **clamped** to 1-90 (`0` → 1, `500` → 90);
not an integer → 422 (`field: "days"`). The range ends today (IST) and is
zero-filled: one entry per day, oldest first.

| Field | Source |
|---|---|
| `day` | IST date `YYYY-MM-DD` |
| `items_collected` | `items` whose `first_seen_at` falls on that IST day, `deleted_at IS NULL` (duplicates included) |
| `new_restaurants` | `restaurants.created_at` on that day: every restaurant row is created as a `candidate`; counted whatever its status is now |
| `mentions` | `mentions.created_at` on that day (any `review_status`) |
| `llm_spend_usd` | `llm_budget_day.spent_usd` for that day, else 0 (settled Claude spend; Ollama is free) |
| `requests.youtube` | `quota_usage` youtube/`units`: YouTube Data API quota units; this code charges 1 unit per non-search call, so it equals non-search calls |
| `requests.youtube_search_calls` | `quota_usage` youtube/`search_calls`: `search.list` calls (separate 100/day bucket, not in `units`) |
| `requests.instagram` | `quota_usage` instagram/`requests`: Graph API calls that day (the hourly `calls_hHH` buckets are the same calls split by IST hour) |
| `requests.reddit` | `quota_usage` reddit/`requests`: Arctic Shift HTTP requests, comment-tree fetches included (`comment_trees` counts trees, not requests) |

`totals` sums the range (same fields minus `day`). `today` is the last day
plus `llm_cap_usd` (`llm_budget_day.cap_usd`, or `LLM_DAILY_CAP_USD` when the
day has no row), `llm_reserved_usd` and
`llm_remaining_usd = max(0, cap - reserved - spent)`.

```json
{"timezone":"Asia/Kolkata","from":"2026-11-26","to":"2026-12-09",
 "days":[{"day":"2026-11-26","items_collected":0,"new_restaurants":0,"mentions":0,"llm_spend_usd":0,
          "requests":{"youtube":0,"youtube_search_calls":0,"instagram":0,"reddit":0}}],
 "totals":{"items_collected":3,"new_restaurants":2,"mentions":1,"llm_spend_usd":0.35,
           "requests":{"youtube":340,"youtube_search_calls":3,"instagram":30,"reddit":120}},
 "today":{"day":"2026-12-09","items_collected":2,"new_restaurants":1,"mentions":1,"llm_spend_usd":0,
          "requests":{"youtube":340,"youtube_search_calls":3,"instagram":30,"reddit":0},
          "llm_reserved_usd":0,"llm_cap_usd":0.5,"llm_remaining_usd":0.5}}
```

```bash
curl -s 'http://localhost:8080/api/stats/daily?days=30'
```

### GET /api/health/rails

`200 {"checked_at": RFC3339, "rails": [Rail × 5]}`, always in this order:

| `id` | `name` | `platform` | `quota` |
|---|---|---|---|
| `youtube` | YouTube API | `youtube` | `units` used today / `youtube.daily_units` (10,000), `window: "day"` |
| `instagram` | Instagram Graph API | `instagram` | `calls` this IST clock hour (`calls_hHH`) / `instagram.calls_per_hour` (200), `window: "hour"` |
| `arctic_shift` | Arctic Shift | `reddit` | `requests` today / `arctic_shift.daily_cap` (2,000), `window: "day"` |
| `ollama` | Ollama | `null` | `null` |
| `claude` | Claude | `null` | `usd`: `llm_budget_day.spent_usd` today / cap (`llm_budget_day.cap_usd`, else `LLM_DAILY_CAP_USD`), `window: "day"` |

Rail:

```json
{"id":"instagram","name":"Instagram Graph API","platform":"instagram","configured":true,
 "status":"paused","status_reason":"breaker open until 2026-12-09T10:20:00Z",
 "breaker":{"state":"open","consecutive_failures":3,"paused_until":"2026-12-09T10:20:00Z","blocked_until":"2026-12-09T10:20:00Z"},
 "quota":{"used":4,"limit":200,"unit":"calls","window":"hour"},
 "last_success_at":"2026-12-09T08:00:00Z","last_error":{"at":"2026-12-09T09:50:00Z","message":"graph 500"}}
```

- `configured`: YouTube = `YOUTUBE_API_KEY` set; Instagram = `META_ACCESS_TOKEN` and
  `IG_BUSINESS_ACCOUNT_ID` set; Arctic Shift = always (no key). Ollama / Claude = the client
  wired into `Server.Extra` (`jobs.ExtraOllama` / `jobs.ExtraClaude`; a key present with `nil` means
  off); when the key is absent, the env: `OLLAMA_URL` + `OLLAMA_MODEL`, `ANTHROPIC_API_KEY` +
  `llm.claude_model`.
- `breaker` (platform rails only, `null` for LLM rails): `state` is the **effective** state from
  `ratelimit.Status`: `closed`, `open` (pause running), `half_open` (pause over, next request is a
  trial) or `stopped` (3rd pause today, until IST midnight). `blocked_until` is the effective hold end
  (pause, 429 hold, backoff step) or `null`.
- `last_success_at`: platforms = newest `crawl_jobs.finished_at` with `status = 'succeeded'` (joined to
  `targets` for the platform); Ollama = newest `extractions.created_at` with `method = 'ollama'` and no
  `output.invalid_output`; Claude = newest `llm_ledger.settled_at` with `status = 'settled'`.
- `last_error` (`{at, message}` or `null`), the newest of: platforms = `crawl_jobs` with
  `status = 'failed'` (`finished_at`, `error`) and the breaker's `last_error` at `updated_at` while
  `consecutive_failures > 0`; Ollama = the last entry of `river_job.errors` of `enrich_llm` jobs with
  `args.tier = 'ollama'` and Ollama extractions with `invalid_output`; Claude = `llm_ledger` rows with
  `status = 'released'` and an `error` (the provider call failed, spend-limit errors included) and
  Claude extractions with `invalid_output`.
- `status`, first rule that matches:
  1. `off`: not configured.
  2. `paused`: breaker effective state `open` or `stopped` and the pause is still running.
  3. `degraded`: breaker `half_open`; or a short hold is active (429 / backoff / provider quota);
     or `quota.used >= 90%` of `quota.limit` (YouTube also when `search_calls` ≥ 90% of 100); or
     `consecutive_failures > 0` (the most recent request failed); or `last_error.at` is newer than
     `last_success_at` (or there is an error and no success). Claude: daily cap 0, spend ≥ 90% of the
     cap, or last error newer than last success. Ollama: last error newer than last success.
  4. `ok`.
- `status_reason`: a short human-readable reason, `null` when `ok`.

```bash
curl -s http://localhost:8080/api/health/rails
```

### GET /api/exceptions?type=&platform=&since=&until=&limit=&cursor=

One feed of things that need attention, newest first.

| Param | Meaning |
|---|---|
| `type` | comma list of the types below (default: all); an unknown type → 422 |
| `platform` | youtube, instagram or reddit (rows without a platform are then excluded); else 422 |
| `since`, `until` | RFC 3339; `until` defaults to now, `since` to `until` − 7 days; bad value or `since > until` → 422 |
| `limit` | 1-200, default 50; out of range → 422 |
| `cursor` | `next_cursor` of the previous page (opaque; base64url of `{"a": at, "i": id}`); malformed → 422 |

`200 {"exceptions": [Exception], "next_cursor": string|null, "types": [string], "since": RFC3339, "until": RFC3339}`.
Rows with `since <= at <= until`, ordered `at DESC, id DESC` (byte order).

Exception:

```json
{"id":"failed_job:42","type":"failed_job","platform":"reddit","severity":"error",
 "title":"Fetch failed: reddit subreddit bangalore","detail":"arctic shift: 404 subreddit banned",
 "at":"2026-12-09T09:00:00Z",
 "links":{"run_id":12,"job_id":42,"item_id":null,"restaurant_id":null,"mention_id":null}}
```

`id` is a stable opaque string; `links.job_id` is always a `crawl_jobs` id (open it through
`GET /api/runs/{run_id}/jobs`); `detail` is at most 1000 characters.

| `type` | Source | `severity` | `at` | `links` |
|---|---|---|---|---|
| `failed_job` | `crawl_jobs.status = 'failed'` | error | `finished_at` | run, job |
| `breaker_trip` | (a) `platform_breakers` rows now `open` or `stopped`; id `breaker_trip:<platform>:<updated_at epoch>` | error if stopped, else warning | `updated_at` | none |
| | (b) `crawl_jobs` whose `error` is a breaker block (`… blocked until … (breaker): …`); id `breaker_trip:job:<id>` | warning | `finished_at`, else `started_at`, else `created_at` | run, job |
| `quota_block` | `crawl_jobs` whose `error` is a quota block (`… blocked until … (quota): …`, written by the fetch worker when a daily/hourly cap refuses a request; the job is `snoozed`) | warning | `finished_at`, else `started_at`, else `created_at` | run, job |
| `injection_suspected` | `extractions.injection_suspected = true` | warning | `created_at` | item; run via `llm_ledger.run_id` when the extraction has a ledger row |
| `low_confidence_mention` | `mentions.review_status = 'review'` and `confidence < confidence.approve_at` (0.85) | info | `created_at` | item, restaurant, mention |
| `budget_snooze` | `river_job` kind `enrich_llm` with `metadata.snoozes > 0` (the enrich worker snoozes only on `llm.ErrBudgetExhausted`, until 00:01 IST) | warning while `state = 'scheduled'`, else info | `attempted_at` (latest attempt start), else `created_at` | item, run (from job args) |

**Limitations (what the schema does not record):**

- Breaker history is not stored: `platform_breakers` keeps only the current state plus
  `pauses_today`. A trip that already closed is gone (except through crawl jobs that were held by it,
  rule (b)).
- `crawl_jobs` has no `updated_at`; a snoozed job's time is its `started_at`/`created_at`, and when a
  snoozed job later succeeds its `error` is cleared, so its quota/breaker row disappears.
- Quota or breaker blocks of `reddit_refetch` and `reddit_comment_tree` jobs, and Reddit polls skipped at
  the daily cap, are only River snoozes/logs with no reason stored: not listed.
- River stores no snooze reason or snooze time, only `metadata.snoozes` (a count), `scheduled_at` and
  `attempted_at`; the budget-snooze `at` is therefore the latest attempt start. River deletes finalized
  jobs after its retention period, so old budget snoozes vanish. Claude Batch items that wait because the
  budget is exhausted stay in `llm_batch_pending` without a reason and are not listed; a planner call
  refused for budget is a 503 and is not stored.

```bash
curl -s 'http://localhost:8080/api/exceptions?type=failed_job,quota_block&platform=reddit&limit=20'
curl -s 'http://localhost:8080/api/exceptions?since=2026-12-01T00:00:00Z&cursor=eyJhIjoi...'
```

### GET /api/policy

The active crawl policy from the loaded config (no writes). Durations are
`{"duration": "<Go duration>", "seconds": number}`. Example with the default
config (region ids and counts are illustrative; they depend on the seeded regions):

```json
{"schedule":{"enabled":true,"days":["mon","wed","fri"],"time":"06:00","timezone":"Asia/Kolkata",
             "next_run_at":"2026-12-11T00:30:00Z","catch_up_on_start":true},
 "reddit_polling":{"enabled":true,"interval":{"duration":"20m0s","seconds":1200},
                   "per_target_window":{"duration":"1h0m0s","seconds":3600},
                   "final_refetch_after":{"duration":"48h0m0s","seconds":172800}},
 "limits":{
   "arctic_shift":{"daily_requests":2000,"per_minute":15,"min_interval":{"duration":"3s","seconds":3},
                   "max_jitter":{"duration":"2s","seconds":2},"page_limit":100,"comment_trees_per_day":300,
                   "request_timeout":{"duration":"1m0s","seconds":60}},
   "youtube":{"daily_units":10000,"search_calls_per_day":100,"requests_per_second":5,"comment_pages_per_video":1,
              "refresh_after":{"duration":"600h0m0s","seconds":2160000},"max_data_age":{"duration":"720h0m0s","seconds":2592000}},
   "instagram":{"calls_per_hour":200,"hashtags_enabled":false,"media_limit":25},
   "per_target":{"max_pages_per_target":3,"max_items_per_target":200,"max_lookback":{"duration":"2160h0m0s","seconds":7776000}}},
 "cooldown":{
   "breakers":[
     {"platform":"youtube","failures_before_pause":3,"pause_for":{"duration":"30m0s","seconds":1800},"pauses_before_stop":3,
      "rate_limit_penalty_factor":0.5,"rate_limit_penalty_for":{"duration":"1h0m0s","seconds":3600},
      "backoff":{"kind":"exponential","steps":[],"initial":{"duration":"5s","seconds":5},"multiplier":4,
                 "max":{"duration":"2m0s","seconds":120},"jitter":0.5}},
     {"platform":"instagram","...":"same shape"},
     {"platform":"reddit","failures_before_pause":3,"pause_for":{"duration":"30m0s","seconds":1800},"pauses_before_stop":3,
      "rate_limit_penalty_factor":0.5,"rate_limit_penalty_for":{"duration":"1h0m0s","seconds":3600},
      "backoff":{"kind":"steps","steps":[{"duration":"30s","seconds":30},{"duration":"2m0s","seconds":120},
                 {"duration":"8m0s","seconds":480}],"initial":null,"multiplier":null,"max":null,"jitter":0.2}}],
   "incremental":{"overlap":{"duration":"1h0m0s","seconds":3600},"initial_lookback":{"duration":"168h0m0s","seconds":604800},
                  "search_min_new_ratio":0.1,"search_low_pages":2}},
 "llm":{"daily_cap_usd":0.5,"run_cap_usd":0.1,"claude_model":"claude-haiku-5-5","extract_max_tokens":200,
        "tiers":{"ollama":true,"claude":false},"calibration_sample_rate":0.02,
        "low_confidence_escalation_threshold":0.6,"high_value_min_score":500,"batch_min_items":5,
        "batch_poll_every":{"duration":"2m0s","seconds":120}},
 "confidence":{"approve_at":0.85,"review_at":0.5,"min_trigram_similarity":0.45,
               "priors":{"alias":0.9,"claude":0.85,"manual":0.99,"ollama":0.7,"trigram":0.6}},
 "region_focus":{"regions":[{"id":3,"name":"Bengaluru","level":"city","parent_id":2,"parent_name":"Karnataka",
                             "enabled_targets":2,"platforms":["reddit"]}],
                 "targets_without_region":0,
                 "levels":[{"level":"country","regions":1},{"level":"state","regions":8},{"level":"district","regions":0},
                           {"level":"city","regions":12},{"level":"locality","regions":40}]}}
```

- `schedule`: `schedule.*`; `days` normalized to three-letter lower case; `next_run_at` is
  `jobs.ParseSlotSpec(schedule).Next(now)` (UTC), `null` when the schedule is disabled.
- `reddit_polling.enabled` = `schedule.enabled` and `reddit_poll_every > 0`; `per_target_window`: each
  target is fetched at most once per clock hour (fetch jobs are unique per target per hour);
  `final_refetch_after` = `arctic_shift.refetch_after`.
- `cooldown.breakers` come from `ratelimit.{YouTube,Instagram,ArcticShift}Config` (all three use the
  `arctic_shift` breaker counts); `backoff.kind` is `steps` (Arctic Shift, `steps` + `jitter` fraction) or
  `exponential` (`initial`, `multiplier`, `max`, `jitter` = randomization factor); unused fields are `null`
  / `[]`.
- `llm.tiers`: same rule as `configured` in `/api/health/rails`; `daily_cap_usd` = `LLM_DAILY_CAP_USD`
  (the cap a new `llm_budget_day` row gets).
- `region_focus.regions`: regions referenced by **enabled** targets (most targets first);
  `targets_without_region`: enabled targets with no region; `levels`: region count per level in the
  `regions` table, in planner order (country, state, district, city, locality).

```bash
curl -s http://localhost:8080/api/policy
```

## Wiring (for operators)

- The SSE hub is started in `cmd/server/main.go` (`events.NewHub(pool, log)`, stopped through
  `http.Server.RegisterOnShutdown` and on context cancel).
- The planner's LLM clients are registered in `cmd/server/wire.go` with one line:
  `planner.SetCompleters(deps.Extra, claudeClient, ollamaClient)` (tried in that order). Without it
  `POST /api/prompts/plan` answers 503 and every other endpoint works.
