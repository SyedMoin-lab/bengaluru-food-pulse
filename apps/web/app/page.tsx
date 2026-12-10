import { RestaurantTable } from "@/components/restaurant-table";
import { PageHeader } from "@/components/shell/app-shell";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { data } from "@/lib/data";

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
      <RestaurantTable restaurants={data.restaurants} />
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
