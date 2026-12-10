# Prompts

Versioned prompt templates, embedded into the binary by `embed.go`.

- `plan_v1.md`: turns a user's request into a CrawlPlan JSON (no tools, never sees scraped text).
- `extract_v1.md`: extracts restaurants from one item (no tools; scraped text arrives JSON-encoded in `untrusted_content`).

Rules: a released file is never edited. Changing a prompt means adding
`*_v2.md` and switching the code to it, so every stored `prompt_sha256` keeps
pointing at the exact text that produced it.
