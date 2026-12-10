import { describe, expect, it } from "vitest";

import type { RegionNode } from "@/lib/api/types";

import { flattenRegions, parseRegionId } from "./region-context";

const tree: RegionNode[] = [
  {
    id: 1,
    level: "country",
    parent_id: null,
    name: "India",
    lat: null,
    lon: null,
    pincode_prefixes: [],
    aliases: [],
    children: [
      {
        id: 2,
        level: "state",
        parent_id: 1,
        name: "Karnataka",
        lat: null,
        lon: null,
        pincode_prefixes: [],
        aliases: [],
        children: [
          {
            id: 3,
            level: "city",
            parent_id: 2,
            name: "Bengaluru",
            lat: null,
            lon: null,
            pincode_prefixes: [],
            aliases: ["Bangalore"],
          },
        ],
      },
    ],
  },
];

describe("flattenRegions", () => {
  it("lists every region with its depth and path", () => {
    expect(flattenRegions(tree)).toEqual([
      { id: 1, name: "India", level: "country", depth: 0, path: "India", aliases: [] },
      {
        id: 2,
        name: "Karnataka",
        level: "state",
        depth: 1,
        path: "India / Karnataka",
        aliases: [],
      },
      {
        id: 3,
        name: "Bengaluru",
        level: "city",
        depth: 2,
        path: "India / Karnataka / Bengaluru",
        aliases: ["Bangalore"],
      },
    ]);
  });
});

describe("parseRegionId", () => {
  it("accepts only positive integer ids", () => {
    expect(parseRegionId("12")).toBe(12);
    expect(parseRegionId(null)).toBeNull();
    expect(parseRegionId("")).toBeNull();
    expect(parseRegionId("0")).toBeNull();
    expect(parseRegionId("1.5")).toBeNull();
    expect(parseRegionId("abc")).toBeNull();
  });
});
