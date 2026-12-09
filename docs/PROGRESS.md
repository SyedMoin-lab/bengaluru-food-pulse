# Progress

Command output from the take-home build, 2026-12-10.

## Phase 1: narrow the scope

Removed:
- the YouTube connector and its quotas;
- the planner and prompt endpoints, SSE, the dashboard, rails, exceptions and policy endpoints;
- the image proxy and Ollama;
- the scheduler and catch-up (collection runs from the CLI and `POST /api/runs`);
- non-Bengaluru regions.

Kept:
- Postgres and River (fetch, process and score queues);
- the Arctic Shift connector with its limits and the Instagram `business_discovery` connector;
- the pipeline;
- the Claude client with structured outputs, batch support and the $0.50/day ledger.

Added:
- the restaurant catalogue (22 restaurants, 108 aliases, 10 verified Instagram handles);
- strict config loading;
- the alias probe.

```
$ go test ./...            (apps/api, TEST_DATABASE_URL on localhost:5434)
ok  bengaluru-food-pulse/api/cmd/server
ok  bengaluru-food-pulse/api/internal/api
ok  bengaluru-food-pulse/api/internal/config
ok  bengaluru-food-pulse/api/internal/connectors
ok  bengaluru-food-pulse/api/internal/connectors/arcticshift
ok  bengaluru-food-pulse/api/internal/connectors/instagram
ok  bengaluru-food-pulse/api/internal/db
ok  bengaluru-food-pulse/api/internal/geo
ok  bengaluru-food-pulse/api/internal/jobs
ok  bengaluru-food-pulse/api/internal/llm
ok  bengaluru-food-pulse/api/internal/match
ok  bengaluru-food-pulse/api/internal/pipeline
ok  bengaluru-food-pulse/api/internal/ratelimit
ok  bengaluru-food-pulse/api/internal/score
```

## Minimal pipeline, scoring and site

`server mentions`: list Arctic Shift posts, match aliases, dedupe, have Haiku read each mention, weigh, score, then export `apps/web/public-data/restaurants.json`.

```
$ LIST_PAGES=0 ./bin/server.exe mentions
posts fetched 1700, mentions 66 (duplicates 1), read 65, restaurants scored 4/22, city mean 3.51, spent this run $0.0124

$ pnpm typecheck && pnpm lint && pnpm test && pnpm build   (apps/web)
Tests  12 passed (12)
✓ Generating static pages using 6 workers (27/27)
```

Arctic Shift's keyword search answered "Timeout. Maybe slow down a bit" for most queries on 2026-12-10, so the pipeline pages through the subreddit listing instead. The README lists what is left out.
