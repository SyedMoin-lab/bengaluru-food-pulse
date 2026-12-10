"use client";

import Link from "next/link";
import { useMemo, useState } from "react";

import { ScoreBar } from "@/components/score-bar";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { ASPECTS, fmt, type Restaurant } from "@/lib/data";
import { rankBySlug, SORTS, type SortKey, sortRestaurants } from "@/lib/rank";


export function RestaurantTable({ restaurants }: { restaurants: Restaurant[] }) {
  const [query, setQuery] = useState("");
  const [category, setCategory] = useState<string>("all");
  const [sort, setSort] = useState<SortKey>("score");

  const categories = useMemo(
    () => ["all", ...Array.from(new Set(restaurants.map((r) => r.category))).sort()],
    [restaurants],
  );
  const ranks = useMemo(() => rankBySlug(restaurants), [restaurants]);
  const rows = useMemo(() => {
    const q = query.trim().toLowerCase();
    const shown = restaurants.filter(
      (r) =>
        (category === "all" || r.category === category) &&
        (!q || r.name.toLowerCase().includes(q) || r.area.toLowerCase().includes(q)),
    );
    return sortRestaurants(shown, sort);
  }, [restaurants, query, category, sort]);

  return (
    <Card>
      <CardContent className="space-y-3">
        <div className="flex flex-wrap items-center gap-2">
          <Input
            aria-label="Search by name or area"
            className="w-56"
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Search name or area"
            value={query}
          />
          <div className="flex flex-wrap gap-1" role="group" aria-label="Category">
            {categories.map((c) => (
              <Button
                aria-pressed={category === c}
                className="cursor-pointer capitalize"
                key={c}
                onClick={() => setCategory(c)}
                size="sm"
                variant={category === c ? "default" : "outline"}
              >
                {c}
              </Button>
            ))}
          </div>
          <div className="ml-auto flex items-center gap-1" role="group" aria-label="Sort by">
            <span className="text-muted-foreground text-xs">Sort</span>
            {SORTS.map((s) => (
              <Button
                aria-pressed={sort === s.key}
                className="cursor-pointer"
                key={s.key}
                onClick={() => setSort(s.key)}
                size="sm"
                variant={sort === s.key ? "secondary" : "ghost"}
              >
                {s.label}
              </Button>
            ))}
          </div>
        </div>
        <div className="overflow-x-auto">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-10">#</TableHead>
                <TableHead>Restaurant</TableHead>
                <TableHead>Score and 80% interval</TableHead>
                <TableHead className="text-right">n_eff</TableHead>
                <TableHead className="text-right">Mentions</TableHead>
                <TableHead>Strongest aspect</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.length === 0 ? (
                <TableRow>
                  <TableCell className="text-center text-muted-foreground" colSpan={6}>
                    No restaurant matches.
                  </TableCell>
                </TableRow>
              ) : null}
              {rows.map((r) => {
                const best = ASPECTS.filter((a) => r.aspects[a] !== null).sort(
                  (a, b) => (r.aspects[b] ?? 0) - (r.aspects[a] ?? 0),
                )[0];
                return (
                  <TableRow key={r.slug}>
                    <TableCell className="text-muted-foreground tabular-nums">
                      {ranks.get(r.slug) ?? "–"}
                    </TableCell>
                    <TableCell>
                      <Link
                        className="cursor-pointer font-medium hover:underline"
                        href={`/restaurants/${r.slug}`}
                      >
                        {r.name}
                      </Link>
                      <div className="text-muted-foreground text-xs">
                        {r.area} · {r.category}
                      </div>
                    </TableCell>
                    <TableCell>
                      <div className="flex flex-wrap items-center gap-2">
                        <ScoreBar result={r.result} />
                        {r.result.badge === "low evidence" ? (
                          <Badge variant="outline">low evidence</Badge>
                        ) : null}
                      </div>
                    </TableCell>
                    <TableCell className="text-right tabular-nums">
                      {fmt(r.result.n_eff, 1)}
                    </TableCell>
                    <TableCell className="text-right tabular-nums">{r.result.mentions}</TableCell>
                    <TableCell className="text-sm capitalize">
                      {best ? `${best} ${fmt(r.aspects[best])}` : "–"}
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        </div>
      </CardContent>
    </Card>
  );
}
