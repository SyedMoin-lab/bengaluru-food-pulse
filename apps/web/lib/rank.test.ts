import { describe, expect, it } from "vitest";

import type { Restaurant } from "@/lib/data";
import { rankBySlug, sortRestaurants } from "@/lib/rank";

function r(slug: string, score: number | null, mentions: number): Restaurant {
  return {
    slug,
    name: slug.toUpperCase(),
    area: "x",
    category: "restaurant",
    result: { score, low: null, high: null, raw: null, n_eff: 0, mentions, badge: "" },
    aspects: { quality: null, value: null, taste: null, service: null, ambience: null, consistency: null },
    mentions: null,
  };
}

const list = [r("b", 3.4, 9), r("a", null, 30), r("c", 3.7, 2)];

describe("rankBySlug", () => {
  it("ranks only scored restaurants, best first", () => {
    const ranks = rankBySlug(list);
    expect(ranks.get("c")).toBe(1);
    expect(ranks.get("b")).toBe(2);
    expect(ranks.has("a")).toBe(false);
  });
});

describe("sortRestaurants", () => {
  it("puts unscored restaurants last when sorting by score", () => {
    expect(sortRestaurants(list, "score").map((x) => x.slug)).toEqual(["c", "b", "a"]);
  });
  it("sorts by mentions and by name", () => {
    expect(sortRestaurants(list, "mentions").map((x) => x.slug)).toEqual(["a", "b", "c"]);
    expect(sortRestaurants(list, "name").map((x) => x.slug)).toEqual(["a", "b", "c"]);
  });
  it("does not change the input order", () => {
    sortRestaurants(list, "name");
    expect(list.map((x) => x.slug)).toEqual(["b", "a", "c"]);
  });
});
