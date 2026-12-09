# Bengaluru Food Pulse: web

Next.js (App Router) with shadcn/ui components from the Cortexcn kit, Hugeicons, light and dark mode.

The site is static: it reads the snapshot `public-data/restaurants.json` that `go run ./cmd/server mentions` (in `apps/api`) writes. There is no live API call from the browser.

```sh
pnpm dev        # http://localhost:3000
pnpm typecheck
pnpm lint
pnpm test       # Vitest
pnpm build
```
