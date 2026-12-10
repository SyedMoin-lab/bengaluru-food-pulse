import type { Restaurant } from "@/lib/data";

export type SortKey = "score" | "mentions" | "name";

export const SORTS: { key: SortKey; label: string }[] = [
  { key: "score", label: "Score" },
  { key: "mentions", label: "Mentions" },
  { key: "name", label: "Name" },
];

/** Rank is fixed by score, whatever the table is sorted or filtered by. */
export function rankBySlug(restaurants: Restaurant[]): Map<string, number> {
  const scored = restaurants
    .filter((r) => r.result.score !== null)
    .sort((a, b) => (b.result.score ?? 0) - (a.result.score ?? 0));
  return new Map(scored.map((r, i) => [r.slug, i + 1]));
}

export function sortRestaurants(restaurants: Restaurant[], key: SortKey): Restaurant[] {
  const out = [...restaurants];
  if (key === "name") return out.sort((a, b) => a.name.localeCompare(b.name));
  if (key === "mentions") {
    return out.sort((a, b) => b.result.mentions - a.result.mentions || a.name.localeCompare(b.name));
  }
  return out.sort(
    (a, b) =>
      (b.result.score ?? -1) - (a.result.score ?? -1) ||
      b.result.mentions - a.result.mentions ||
      a.name.localeCompare(b.name),
  );
}
