# Food Pulse: full platform

> **Disclaimer: please don't use this code or its corpus.** I'm trusting you with the entire codebase and the data it collects so you can evaluate my take-home. Please don't use it, or any part of it, on your own behalf. All rights reserved; see [LICENSE](LICENSE).

This branch is the larger platform the take-home was cut from. The take-home itself (Bengaluru Food Pulse, with its scores and static site) is on the `main` branch, whose README has the full architecture, the reasons for Go and Next.js, and the roadmap.

Food Pulse collects food and restaurant discussion about Indian cities from YouTube, Instagram and Reddit (Reddit only through the Arctic Shift archive, never reddit.com), turns it into clean items, and links each item to restaurants and regions with a confidence score.

- **apps/api:** one Go binary: HTTP API with live events (SSE), River job queues, connectors for YouTube, Instagram and Arctic Shift with per-platform rate limits and circuit breakers, a cleaning pipeline (sanitize, markdown, normalize, hashes), region and restaurant matching, an LLM layer (Ollama locally, Claude Haiku optional with a daily budget cap) and a crawl planner.
- **apps/web:** Next.js 16 dashboard with shadcn/ui.
- **Postgres 16** for app tables and queues; goose migrations.

Docs: [architecture](docs/ARCHITECTURE.md), [API](docs/API.md), [progress log](docs/PROGRESS.md).

## Run

Needs Go 1.25+, Node 22 with pnpm, and Docker.

```
cp .env.example .env          # fill in keys you have; all are optional
docker compose up -d          # Postgres on localhost:5433
cd apps/api && go run ./cmd/server migrate && go run ./cmd/server seed && go run ./cmd/server serve
cd apps/web && pnpm install && pnpm dev    # http://localhost:3000
```

Tests: `cd apps/api && go test ./...` (set `TEST_DATABASE_URL` for the database tests) and `cd apps/web && pnpm test`.
