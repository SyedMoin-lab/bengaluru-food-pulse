# Bengaluru Food Pulse

> **Not licensed for use.** This code is shared only so reviewers can evaluate my take-home submission. All rights reserved: it may not be copied, modified, deployed or used in any product or service without my written permission. See [LICENSE](LICENSE).

The larger platform this take-home was cut from (YouTube, Instagram and Reddit connectors, job queues, matching, dashboard) is on the `full` branch.

Scores Bengaluru restaurants from what people say about them on Reddit, and shows the evidence behind every number: which posts were used, what the model read in each one, and why each post weighs what it does.

Reddit data comes only from the [Arctic Shift](https://github.com/ArthurHeitmann/arctic_shift) archive API. The code never sends a request to a Reddit domain.

## What it does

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
