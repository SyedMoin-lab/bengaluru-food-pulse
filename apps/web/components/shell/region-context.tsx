"use client";

import { useQuery } from "@tanstack/react-query";
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useMemo,
  useSyncExternalStore,
} from "react";

import { api, keys } from "@/lib/api";
import type { RegionNode } from "@/lib/api/types";

/** A region with its path, flattened from the tree for menus and lookups. */
export interface FlatRegion {
  id: number;
  name: string;
  level: RegionNode["level"];
  depth: number;
  /** "India / Karnataka / Bengaluru". */
  path: string;
  aliases: string[];
}

export function flattenRegions(
  nodes: RegionNode[],
  depth = 0,
  parents: string[] = [],
): FlatRegion[] {
  const out: FlatRegion[] = [];
  for (const node of nodes) {
    const path = [...parents, node.name];
    out.push({
      id: node.id,
      name: node.name,
      level: node.level,
      depth,
      path: path.join(" / "),
      aliases: node.aliases,
    });
    if (node.children?.length) {
      out.push(...flattenRegions(node.children, depth + 1, path));
    }
  }
  return out;
}

interface RegionValue {
  /** The region focus chosen in the top bar; null = all regions. */
  regionId: number | null;
  region: FlatRegion | null;
  regions: FlatRegion[];
  setRegionId: (id: number | null) => void;
}

const RegionContext = createContext<RegionValue | null>(null);
const STORAGE_KEY = "food-pulse.region";

const regionListeners = new Set<() => void>();

function subscribeRegion(listener: () => void) {
  regionListeners.add(listener);
  const onStorage = (event: StorageEvent) => {
    if (event.key === STORAGE_KEY) listener();
  };
  window.addEventListener("storage", onStorage);
  return () => {
    regionListeners.delete(listener);
    window.removeEventListener("storage", onStorage);
  };
}

/** Reads the saved region id; anything but a positive integer means none. */
export function parseRegionId(saved: string | null): number | null {
  const id = saved ? Number(saved) : Number.NaN;
  return Number.isInteger(id) && id > 0 ? id : null;
}

function readRegionId() {
  return parseRegionId(window.localStorage.getItem(STORAGE_KEY));
}

/** Holds the top bar's region focus; pages use it as their default filter. */
export function RegionProvider({ children }: { children: ReactNode }) {
  const regionId = useSyncExternalStore(
    subscribeRegion,
    readRegionId,
    () => null,
  );
  const { data } = useQuery({
    queryKey: keys.regions,
    queryFn: ({ signal }) => api.regions({ signal }),
    staleTime: 5 * 60_000,
  });
  const regions = useMemo(
    () => flattenRegions(data?.regions ?? []),
    [data?.regions],
  );

  const setRegionId = useCallback((id: number | null) => {
    if (id === null) window.localStorage.removeItem(STORAGE_KEY);
    else window.localStorage.setItem(STORAGE_KEY, String(id));
    for (const listener of regionListeners) listener();
  }, []);

  const value = useMemo<RegionValue>(
    () => ({
      regionId,
      region: regions.find((r) => r.id === regionId) ?? null,
      regions,
      setRegionId,
    }),
    [regionId, regions, setRegionId],
  );

  return (
    <RegionContext.Provider value={value}>{children}</RegionContext.Provider>
  );
}

export function useRegion(): RegionValue {
  const value = useContext(RegionContext);
  if (!value) throw new Error("useRegion must be used inside RegionProvider");
  return value;
}
