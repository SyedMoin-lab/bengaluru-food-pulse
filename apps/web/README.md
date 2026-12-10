# apps/web

The Food Pulse dashboard: Next.js (App Router) + shadcn/ui (base-vega),
Hugeicons, TanStack Query, light and dark mode. It talks only to the Go API in
`apps/api`; the browser never calls Reddit or any other platform directly.

```bash
pnpm dev        # http://localhost:3000 (API expected on :8080)
pnpm typecheck  # next typegen && tsc --noEmit
pnpm lint
pnpm test       # Vitest: API client, live-event cache logic, formatters
pnpm build
```

`NEXT_PUBLIC_API_URL` (default `http://localhost:8080`) points at the API; see
`.env.example`. Secrets live in the root `.env`, never here.

- `lib/api/`: typed client matching the Go JSON, query keys, SSE cache updates.
- `hooks/use-live-events.tsx`: one EventSource on `/api/events` for the app.
- `components/shell/`: rail, top bar (region switcher, search, theme).
- `components/treasury/`, `components/cortexcn*/`: copied from the Cortexcn
  registry (`D:\cortexcn.dev\packages\ui`), lucide swapped for Hugeicons.
- Images load only through `/api/image-proxy`; `i.redd.it` and
  `preview.redd.it` show an "Image on Reddit" link instead.
