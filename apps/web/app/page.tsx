import Link from "next/link";

import { ScoreBar } from "@/components/score-bar";
import { PageHeader } from "@/components/shell/app-shell";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { ASPECTS, data, fmt } from "@/lib/data";

export default function RestaurantsPage() {
  const c = data.counts;
  return (
    <>
      <PageHeader
        description={`From ${data.sources.join(", ")}, read by ${data.model}. Snapshot ${data.generated_at.slice(0, 10)}.`}
        title="Bengaluru restaurants"
      />
      <div className="grid @3xl:grid-cols-4 grid-cols-2 gap-2">
        <Stat label="Posts read from Arctic Shift" value={c.posts_fetched} />
        <Stat label="Restaurant mentions" value={c.mentions} />
        <Stat label="Duplicates dropped" value={c.duplicates} />
        <Stat label="City mean (0–5)" value={data.city_mean.toFixed(2)} />
      </div>
      <Card>
        <CardContent className="overflow-x-auto p-0">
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
              {data.restaurants.map((r, i) => {
                const best = ASPECTS.filter((a) => r.aspects[a] !== null).sort(
                  (a, b) => (r.aspects[b] ?? 0) - (r.aspects[a] ?? 0),
                )[0];
                return (
                  <TableRow key={r.slug}>
                    <TableCell className="text-muted-foreground tabular-nums">
                      {r.result.score === null ? "–" : i + 1}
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
                    <TableCell className="text-right tabular-nums">
                      {r.result.mentions}
                    </TableCell>
                    <TableCell className="text-sm">
                      {best ? `${best} ${fmt(r.aspects[best])}` : "–"}
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>How the score works</CardTitle>
        </CardHeader>
        <CardContent className="space-y-2 text-muted-foreground text-sm">
          <p>
            Each Reddit post that names a restaurant is read by Claude Haiku, which scores six
            aspects from −2 to +2 (mapped to 0–5) and flags sarcasm, promotion, questions and
            second-hand talk. A mention&apos;s weight multiplies resolution confidence, extraction
            confidence, a first-hand factor, a promotional factor (0.1), a duplicate factor, an
            author cap (1, 0.5, 0.25) and recency (12-month half-life).
          </p>
          <p>
            The score is the weighted mean shrunk toward the city mean as if that were {data.k}{" "}
            extra mentions. The interval is the 10th to 90th percentile of 1,000 bootstrap
            resamples, and n_eff = (Σw)² / Σw². Below n_eff 5 a score is marked low evidence; below
            2 it is not shown.
          </p>
        </CardContent>
      </Card>
    </>
  );
}

function Stat({ label, value }: { label: string; value: number | string | undefined }) {
  return (
    <Card size="sm">
      <CardContent>
        <div className="text-muted-foreground text-xs">{label}</div>
        <div className="font-semibold text-xl tabular-nums">{value ?? "–"}</div>
      </CardContent>
    </Card>
  );
}
