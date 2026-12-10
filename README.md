# Bengaluru Food Pulse

> **Disclaimer: please don't use this code or its corpus.** I'm trusting you with the entire codebase and the data it collected so you can evaluate my take-home. Please don't use it, or any part of it, on your own behalf. All rights reserved; see [LICENSE](LICENSE).

Bengaluru Food Pulse scores Bengaluru restaurants from what people say about them on Reddit, and shows the evidence behind every number: which posts were used, what the model read in each one, and why each post weighs what it does.

**Branches:** `main` (this one) is the take-home. `full` is the larger platform I cut it from: YouTube, Instagram and Reddit connectors, job queues, region and restaurant matching, and a dashboard.

## Scope: what I built in the time I had

I built this under a short deadline and with limited access to AI models and credits, so I chose one complete, working slice (collect → read → weigh → score → show) over many half-built parts. Everything in that slice runs end to end on real data, with tests.

The [full architecture](#full-architecture-planned) below is what I planned. With more time and more AI help I would have built all of it, and if I worked closely with your team I would make this a production-grade application within one to two weeks (see [Roadmap](#roadmap-one-to-two-weeks)).

## What it does

- **Collects** public Reddit posts about Bengaluru food through the [Arctic Shift](https://github.com/ArthurHeitmann/arctic_shift) archive API, never reddit.com, within strict rate limits.
- **Finds** the 22 catalogue restaurants in them by name, nickname, misspelling, and Kannada or Hindi spelling, and skips names that are ordinary words ("Empire", "Toit") unless food is being discussed.
- **Cleans** the text: drops exact and near duplicates and hashes author names so no username is stored or shown.
- **Reads** each mention with Claude Haiku: six aspect scores (quality, value, taste, service, ambience, consistency) with quotes, plus flags for sarcasm, promotion, hearsay and questions, in English, Hindi, Kannada or a mix.
- **Weighs** each mention by how sure the match is, whether the poster ate there, promotion, duplicates, how often one author posts, and how recent it is.
- **Scores** each restaurant with a weighted mean pulled toward the city average, an 80% range, and an honest "low evidence" or "not enough data" badge.
- **Shows** it all on a static website: a ranked list you can search, filter and sort, and one page per restaurant with an aspect chart and every mention used or left out, with its weight broken down.

## Architecture (built)

```mermaid
flowchart LR
  AS["Arctic Shift API<br/>Reddit archive"] -->|"rate-limited<br/>3 s + jitter, 15/min"| C["Collect<br/>server mentions"]
  C --> M["Match<br/>aliases + food context"]
  M --> D["Clean<br/>SHA-256 + simhash dedupe<br/>author hashing"]
  D --> H["Read<br/>Claude Haiku<br/>structured outputs"]
  H --> W["Weigh<br/>7 factors"]
  W --> S["Score<br/>shrinkage + bootstrap"]
  S --> J["restaurants.json"]
  J --> N["Next.js static site"]
  C -.-> K[("data/cache<br/>posts, readings")]
  H -.-> K
  C -.-> PG[("Postgres 16<br/>catalogue, rate-limit state,<br/>LLM budget ledger")]
  H -.-> PG
```

How it flows: one Go command (`go run ./cmd/server mentions`) runs every stage in order. Posts and model readings are cached, so the run can stop and resume, and a rerun costs nothing. Postgres keeps the restaurant catalogue, the rate-limit state shared by every request, and a ledger that stops Claude calls at $0.50 a day. The command writes one JSON file, and Next.js turns it into static pages at build time, so the public site needs no server and no database.

## Full architecture (planned)

```mermaid
flowchart TB
  subgraph SRC["Sources"]
    R["Reddit via Arctic Shift<br/>posts + comment trees, 3-year backfill"]
    Y["YouTube Data API<br/>videos + comments"]
    I["Instagram Graph API<br/>business_discovery + manual CSV"]
  end
  subgraph GO["Go API: one binary"]
    RL["Rate limiter + circuit breaker<br/>per platform"]
    Q["River job queues on Postgres<br/>fetch · process · enrich · score"]
    P["Pipeline<br/>sanitize · normalize · hash · simhash"]
    ER["Entity resolution<br/>alias → pg_trgm fuzzy → Haiku disambiguation"]
    EX["Extraction<br/>Claude Haiku Batch API, structured outputs"]
    SC["Scoring<br/>weights · shrinkage · bootstrap"]
    RS["Reasoning<br/>per-restaurant summary with validated citations"]
    EV["Evaluation<br/>gold set · precision/recall · macro-F1 · rank stability"]
  end
  DB[("Postgres 16<br/>items, mentions, restaurant_scores,<br/>queues, budget ledger")]
  API["JSON API + live events (SSE)"]
  subgraph WEB["Next.js"]
    PUB["Public site<br/>static rankings + evidence"]
    OPS["Ops dashboard<br/>runs, review queue, mentions explorer, evaluation"]
  end
  SRC --> RL --> Q --> P --> ER --> EX --> SC --> RS
  EX --> EV
  Q <--> DB
  SC --> DB
  DB --> API --> OPS
  SC --> PUB
```

| Part | Take-home (`main`) | `full` branch | Still planned |
|---|---|---|---|
| Reddit (Arctic Shift) | Posts from the two food subreddits | Posts, plus a comment-tree fetcher | r/bangalore, 3-year backfill, comments in scoring |
| YouTube | – | Connector | Use in scoring |
| Instagram | 10 handles, verified on official sites | `business_discovery` connector | Meta token, manual CSV fallback |
| Rate limits | Per-platform limits, 429 backoff | Token bucket, circuit breaker | – |
| Jobs | One resumable CLI command | River queues, scheduler | Scheduled refresh in production |
| Cleaning | Hash + simhash dedupe, author hashing | Full pipeline (sanitize, markdown, normalize) | – |
| Matching | Alias + model "is it about this place" | Alias + trigram matcher | Haiku disambiguation step |
| AI reading | Haiku, structured outputs, cached | Ollama + Haiku, crawl planner | Batch API, prompt caching |
| Scoring | Weights, shrinkage, bootstrap range | – | `restaurant_scores` table |
| Reasoning | – | – | Summaries with validated citations |
| Evaluation | – | – | Gold set, precision/recall, macro-F1 |
| Web | Static public site | Dashboard shell, live events | Ops pages |

## Why Go and Next.js

**Go for the backend.**
- The work is long-running, rate-limited crawling with many workers. Goroutines and `context` make concurrency, timeouts and clean cancellation simple.
- One static binary holds the API, the queue workers and the CLI commands. It is easy to deploy and light on memory.
- Postgres is the only infrastructure: `pgx`, the River queue (jobs live in Postgres, enqueued in the same transaction as the data) and goose migrations. No Redis, no separate queue service.
- Strong types and fast tests: `go test ./...` runs in seconds, and the config loader rejects unknown keys so a typo can't silently change behaviour.
- Anthropic ships an official Go SDK, so structured outputs work without hand-written HTTP.

**Next.js for the frontend.**
- The public view is static: every restaurant page is pre-rendered from one JSON file at build time. It's fast, free to host on a CDN, and has nothing to attack.
- The same app grows into the ops dashboard (server components, live updates from the Go API over SSE) without a second frontend.
- TypeScript types mirror the Go JSON, and shadcn/ui gives accessible components with light and dark mode.
- Every restaurant has its own shareable, indexable URL.

## Production practices already in place

- **Respectful collection:** Arctic Shift only, never Reddit domains; 3 s + jitter between requests, 15 a minute, 2,000 a day; the rate halves for an hour after a 429.
- **Cost control:** a Postgres budget ledger caps Claude at $0.50 a day; readings are cached by prompt hash, so reruns are free. The last full run cost $0.0124.
- **Safety with untrusted text:** posts go to the model as JSON-encoded `untrusted_content`, never as instructions; output is forced into a JSON schema; posts that look like prompt injection are logged.
- **Privacy:** author names are salted hashes and never exported; the site shows snippets of at most 300 characters, not raw dumps.
- **Honest numbers:** shrinkage toward the city mean, bootstrap ranges, n_eff, and "low evidence" badges instead of false precision.
- **Reproducibility:** the prompt's SHA-256, the model and the snapshot date are written into the export.
- **Quality gates:** Go unit tests, Vitest, typecheck, lint and a production build all pass; secrets live only in a git-ignored `.env`.

## How it works, step by step

1. **Catalogue.** 22 Bengaluru restaurants in `apps/api/seeds/restaurants.yaml`, each with an area, a category and its aliases: nicknames, abbreviations, misspellings, and Kannada and Hindi spellings. Names that are also ordinary words (Empire, Toit, Truffles, Corner House, MTR, CTR) are marked `needs_context`. Instagram handles appear only where the restaurant's own website links to them (10 of 22). Each was checked on 10 Dec 2026 by fetching that website and finding the instagram.com link; no request was sent to Instagram: @meghana.foods, @truffles.in, @therameshwaramcafe, @cornerhouseicecreams, @hotelempire, @toitbeerco, @thirdwavecoffeeindia, @leonsindia, @vidyarthibhavan, @bygbrewski. The other 12 have no official site or no link on it, so no handle is shown.
2. **Collect.** `server mentions` pages newest-first through r/bangalorefoodies and r/BangaloreFood on Arctic Shift. It uses the existing limits: 3 s between requests plus up to 2 s of jitter, 15 a minute, 2,000 a day, and backoff on 429 and on Arctic Shift's "slow down" answers. Aliases are then matched locally as whole words. A match on a `needs_context` alias also needs a food word nearby.
3. **Clean.** Exact duplicates (SHA-256 of the normalised text) and near duplicates (simhash, Hamming distance ≤ 3) become copies of the earliest post and weigh 0. Authors are hashed with a secret salt and never exported.
4. **Read.** Claude Haiku (`claude-haiku-5-5`) reads each mention through structured outputs (a JSON schema, no tools). The post text is sent JSON-encoded as `untrusted_content`, never as instructions, and the prompt is `apps/api/prompts/extract_v2.md`. For each mention the model returns:
   - six aspect scores (quality, value, taste, service, ambience, consistency), each −2..+2 or null, with the original quote and an English gloss;
   - flags for sarcasm, promotional (with a reason), first-hand and question;
   - the language (en, hi, kn or mixed), whether it is transliterated, and a confidence.

   The prompt includes few-shot examples of Hinglish, Kanglish and sarcasm. Readings are cached, so a rerun costs nothing. A regex rule layer also marks promotions (#ad, discount codes, link in bio…), treats the restaurant's own Instagram handle as promotional, and logs posts that look like prompt injection.
5. **Weigh.** A mention's weight is resolution × extraction confidence × first-hand factor × promo factor × duplicate factor × author cap × recency:
   - resolution is 1 for a distinctive alias and 0.6 for a `needs_context` one, times the model's "about this restaurant" probability;
   - the first-hand factor is 1 if the poster ate there, 0.5 for hearsay and 0.3 for a question;
   - the promo factor is 0.1 for promotional posts;
   - the author cap gives an author's first, second and later posts about one restaurant 1, 0.5 and 0.25;
   - recency has a 12-month half-life.

   Each mention's "why this weight" popover shows every factor.
6. **Score.** A mention's rating is the mean of its aspect scores mapped to 0–5. A restaurant's score is the weighted mean shrunk toward the city mean with k = 5. The site also shows:
   - an 80% interval: the 10th–90th percentile of 1,000 bootstrap resamples;
   - n_eff = (Σw)² / Σw²;
   - a **low evidence** badge below n_eff 5, and **not enough data** (no score) below n_eff 2.
7. **Export and show.** The command writes `apps/web/public-data/restaurants.json`, with snippets of at most 300 characters, quotes and weights, and no raw dumps. The Next.js site in `apps/web` renders it statically: a ranked list you can search, filter by category and sort by score, mentions or name, and a page per restaurant with the score interval, an aspect bar chart, and tabs for the mentions used and the ones left out (with the reason and each weight factor).

## Run it

Needs Go 1.25+, Node 22 with pnpm, and Docker.

```sh
cp .env.example .env              # set ANTHROPIC_API_KEY, AUTHOR_HASH_SALT, CONTACT_EMAIL
docker compose up -d              # Postgres 16 on localhost:5434
cd apps/api
go run ./cmd/server mentions      # collect, read, score, export (resumable)
cd ../web && pnpm install && pnpm dev   # http://localhost:3000
```

Other commands: `go run ./cmd/server serve` starts the JSON API; `collect` runs the River fetch/process queues once from the CLI; `probe-aliases` counts alias mentions per subreddit through the Arctic Shift aggregate endpoint (output in `data/alias_probe.json`).

Tests: `cd apps/api && go test ./...` (set `TEST_DATABASE_URL` for the database tests) and `cd apps/web && pnpm test`.

## Results of the last run

Run on 2026-12-10 (`go run ./cmd/server mentions`). Arctic Shift throttled listing to about one page a minute, so the run stopped after 17 pages:

| | |
|---|---|
| Posts read | 1,700 from r/bangalorefoodies, 2026-08-17 to 2026-12-09 |
| Restaurant mentions found | 66 (6 more dropped: an ambiguous name with no food context) |
| Duplicates | 1 |
| Read by Haiku | 65, for $0.0124 in total |
| Marked promotional | 2 |
| Restaurants with any mention | 12 of 22 |
| Restaurants with a score (n_eff ≥ 2) | 4, all "low evidence" (n_eff < 5) |
| City mean | 3.51 / 5 |

| Restaurant | Score | 80% interval | n_eff | Mentions |
|---|---|---|---|---|
| The Rameshwaram Cafe | 3.67 | 3.45–3.84 | 2.1 | 3 |
| Meghana Foods | 3.61 | 3.43–3.77 | 3.6 | 5 |
| Corner House | 3.52 | 3.44–3.59 | 3.6 | 5 |
| Truffles | 3.39 | 3.26–3.51 | 4.0 | 4 |

With four months of one subreddit, the evidence is thin: shrinkage keeps every score near the city mean, and the badges say so. More history (see below) is the main thing missing.

The alias probe (`data/alias_probe.json`, Arctic Shift aggregate counts of posts over 3 years) was run before the keyword endpoints started timing out. It is partial (some windows went unanswered), but it ranks the catalogue: The Rameshwaram Cafe 163 posts with a distinctive alias, Meghana Foods 127, Empire 13 (+54 on the ambiguous name), Vidyarthi Bhavan 10, and so on.

## What is left out (and why)

This is a time-boxed cut of a larger spec. Not done:

- **r/bangalore.** Arctic Shift's keyword search timed out on it ("Timeout. Maybe slow down a bit"), and paging through the whole subreddit does not fit in the 2,000-requests-a-day limit. Only the two food subreddits are read, and only as far back as the run reached (see above), not 3 years.
- **Comments and comment trees.** Arctic Shift answers comment text search only for windows of about a month, so only posts are read. The client has a comment-tree fetcher that is not wired into this pipeline.
- **Instagram.** The `business_discovery` connector exists, but no Meta token was set up, so there is no Instagram data. Meta's docs give `business_discovery` access to another account's media fields, not its comments, so comment text on other accounts' posts is not available that way. The `data/manual_instagram.csv` fallback was not built.
- **Three-step resolution.** Mentions are found by exact whole-word alias matching plus a model check ("about this restaurant"). The pg_trgm fuzzy step and the separate Haiku disambiguation call are not in this pipeline. The older matcher in `internal/match` does have trigram matching.
- **Batch API.** Readings use the synchronous Messages API with 6 workers. They are cached and cheap (see cost above), but not batched.
- **Per-restaurant reasoning** with validated citations.
- **Evaluation.** There is no 100-mention gold set or labelling page, and so no precision/recall, macro-F1 versus a lexicon baseline, sarcasm/promo P/R, rank stability or split-half reliability. The numbers above are pipeline counts, not accuracy.
- **Mentions explorer, evaluation page, Run page and public/local modes.** The site is only the static public view.
- **`restaurant_scores` table.** Scores live in the exported JSON, not in Postgres.

## Roadmap (one to two weeks)

With one to two weeks working closely with your team, this is how I would make it production-grade:

**Week 1: full corpus and measured accuracy**
- Backfill three years of r/bangalore and the food subreddits, with comments, through a scheduled crawler that stays inside Arctic Shift's limits.
- Add the full three-step entity resolution: alias, then pg_trgm fuzzy match, then a Haiku disambiguation call for the hard cases.
- Move readings to the Batch API with prompt caching to cut cost further.
- Build a 100-mention gold set with a labelling page, and report precision/recall, macro-F1 against a lexicon baseline, sarcasm and promo detection, and rank stability.

**Week 2: product and operations**
- Instagram through a Meta token, with a manual CSV fallback, and YouTube from the `full` branch's connector.
- Per-restaurant summaries with citations that are checked against the stored quotes.
- Scores stored in Postgres (`restaurant_scores`) and refreshed on a schedule.
- Deploy the Go API and managed Postgres next to the static site, add the ops dashboard (runs, review queue, mentions explorer, evaluation), and alert on budget and rate-limit trouble.

## Deploy (not done; steps for the owner)

1. Create a Vercel project from this repository and set **Root Directory** to `apps/web`; the framework is detected as Next.js. No environment variables are needed: the site is static.
2. Deploy, then add the domain `food.syedmoinuddin.com` under Project → Settings → Domains.
3. At the DNS provider of `syedmoinuddin.com`, add `CNAME food → cname.vercel-dns.com` (or the exact target Vercel shows), then wait for Vercel to verify it and issue the certificate.

To refresh the data, rerun `go run ./cmd/server mentions`, commit `apps/web/public-data/restaurants.json`, and push.

## AI tools used

- **Claude Code (Claude Opus)** wrote most of the code under my direction. I decided the scope, reviewed the work, and ran the builds, tests and the real data run.
- **Claude Haiku** (`claude-haiku-5-5`) is part of the product: it reads each mention (aspects, flags, language) through structured outputs, within a $0.50-a-day budget ledger.

## Layout

```
apps/api     Go: Arctic Shift + Instagram connectors, pipeline (cleaning, hashing, simhash),
             Claude client and budget ledger, scoring (internal/score), CLI and JSON API
apps/web     Next.js static site
data/        alias_probe.json (mention counts per restaurant), run cache (gitignored)
```
