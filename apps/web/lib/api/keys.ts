import type {
  ItemsQuery,
  ItemView,
  MentionsQuery,
  RestaurantsQuery,
} from "./types";

/** TanStack Query keys. */
export const keys = {
  health: ["health"] as const,
  runs: ["runs"] as const,
  runsList: (params: object = {}) => ["runs", "list", params] as const,
  run: (id: number) => ["runs", "detail", id] as const,
  runJobs: (id: number) => ["runs", "detail", id, "jobs"] as const,
  quotas: ["quotas"] as const,
  budget: ["budget"] as const,
  items: ["items"] as const,
  itemsList: (params: ItemsQuery) => ["items", "list", params] as const,
  item: (id: number, view: ItemView) => ["items", "detail", id, view] as const,
  snapshot: (id: number) => ["snapshots", id] as const,
  restaurants: ["restaurants"] as const,
  restaurantsList: (params: RestaurantsQuery) =>
    ["restaurants", "list", params] as const,
  mentions: ["mentions"] as const,
  mentionsList: (params: MentionsQuery) =>
    ["mentions", "list", params] as const,
};
