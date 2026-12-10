"use client";

import { useQuery } from "@tanstack/react-query";

import { api, API_URL, keys } from "@/lib/api";
import { cn } from "@/lib/utils";

/** Shows whether the Go API answers GET /health, with its schema version. */
export function ApiStatusBanner() {
  const { data, error, isPending } = useQuery({
    queryKey: keys.health,
    queryFn: ({ signal }) => api.health({ signal }),
    refetchInterval: 30_000,
  });
  const ok = data?.status === "ok";
  return (
    <p
      className={cn(
        "flex items-center gap-2 rounded-lg border px-3 py-2 text-sm",
        error && "border-red-500/40 text-red-700 dark:text-red-400",
      )}
      role="status"
    >
      <span
        className={cn(
          "size-2 rounded-full",
          isPending ? "bg-amber-500" : ok ? "bg-emerald-500" : "bg-red-500",
        )}
      />
      {isPending
        ? `Checking the API at ${API_URL}...`
        : error
          ? (error as Error).message
          : `API ${data?.status} at ${API_URL} · database schema v${data?.db.schema_version ?? "?"}`}
    </p>
  );
}
