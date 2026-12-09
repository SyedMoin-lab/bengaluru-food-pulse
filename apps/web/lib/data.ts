import snapshot from "@/public-data/restaurants.json";

/** The public snapshot written by `server mentions` (apps/api/cmd/server/mentions.go). */

export type AspectName =
  | "quality"
  | "value"
  | "taste"
  | "service"
  | "ambience"
  | "consistency";

export const ASPECTS: AspectName[] = [
  "quality",
  "value",
  "taste",
  "service",
  "ambience",
  "consistency",
];

export interface AspectReading {
  score: number;
  quote: string;
  gloss_en: string;
}

export interface Factors {
  resolution: number;
  extraction: number;
  first_hand: number;
  promo: number;
  duplicate: number;
  author_cap: number;
  recency: number;
}

export interface Mention {
  id: string;
  subreddit: string;
  url: string;
  posted_at: string;
  snippet: string;
  rating: number | null;
  overall: number | null;
  aspects: Partial<Record<AspectName, AspectReading | null>> | null;
  evidence_quote: string;
  gloss_en: string;
  flags: {
    sarcasm: boolean;
    promotional: boolean;
    promo_reason: string;
    first_hand: boolean;
    is_question: boolean;
    language: string;
    transliterated: boolean;
  } | null;
  factors: Factors;
  weight: number;
  excluded?: string;
  duplicate: boolean;
}

export interface ScoreResult {
  score: number | null;
  low: number | null;
  high: number | null;
  raw: number | null;
  n_eff: number;
  mentions: number;
  badge: "" | "low evidence" | "not enough data";
}

export interface Restaurant {
  slug: string;
  name: string;
  area: string;
  category: string;
  instagram?: string;
  website?: string;
  result: ScoreResult;
  aspects: Record<AspectName, number | null>;
  mentions: Mention[] | null;
}

export interface Snapshot {
  generated_at: string;
  model: string;
  prompt_sha256: string;
  city_mean: number;
  k: number;
  half_life_months: number;
  sources: string[];
  counts: Record<string, number>;
  restaurants: Restaurant[];
}

export const data = snapshot as unknown as Snapshot;

export function restaurantBySlug(slug: string): Restaurant | undefined {
  return data.restaurants.find((r) => r.slug === slug);
}

export function fmt(n: number | null | undefined, digits = 2): string {
  return n === null || n === undefined ? "–" : n.toFixed(digits);
}
