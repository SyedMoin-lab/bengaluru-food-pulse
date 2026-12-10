import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";

import { AspectChart } from "@/components/aspect-chart";
import { ScoreBar } from "@/components/score-bar";
import { PageHeader } from "@/components/shell/app-shell";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { WeightPopover } from "@/components/weight-popover";
import { ASPECTS, data, fmt, type Mention, restaurantBySlug } from "@/lib/data";

export function generateStaticParams() {
  return data.restaurants.map((r) => ({ slug: r.slug }));
}

export async function generateMetadata({
  params,
}: PageProps<"/restaurants/[slug]">): Promise<Metadata> {
  const { slug } = await params;
  return { title: restaurantBySlug(slug)?.name ?? "Restaurant" };
}

export default async function RestaurantPage({ params }: PageProps<"/restaurants/[slug]">) {
  const { slug } = await params;
  const r = restaurantBySlug(slug);
  if (!r) notFound();
  const mentions = r.mentions ?? [];
  const used = mentions.filter((m) => !m.excluded && m.weight > 0);
  const left = mentions.filter((m) => m.excluded || m.weight === 0);
  return (
    <>
      <PageHeader
        actions={
          <Link className="cursor-pointer text-sm hover:underline" href="/">
            All restaurants
          </Link>
        }
        description={`${r.area} · ${r.category}${r.instagram ? ` · @${r.instagram} (own account: display only, weight 0)` : ""}`}
        title={r.name}
      />
      <div className="grid @4xl:grid-cols-3 gap-2">
        <Card className="@4xl:col-span-2">
          <CardHeader>
            <CardTitle>Score</CardTitle>
          </CardHeader>
          <CardContent className="space-y-2 text-sm">
            <ScoreBar result={r.result} />
            <p className="text-muted-foreground">
              Weighted mean {fmt(r.result.raw)} from {r.result.mentions} mentions (n_eff{" "}
              {fmt(r.result.n_eff, 1)}), shrunk toward the city mean {fmt(data.city_mean)}.
              {r.result.badge ? ` Marked ${r.result.badge}.` : ""}
            </p>
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle>Aspects (0–5)</CardTitle>
          </CardHeader>
          <CardContent>
            <AspectChart aspects={r.aspects} mentions={used} />
            <p className="mt-2 text-muted-foreground text-xs">
              Tick = neutral (2.5). Count = mentions that rated the aspect.
            </p>
          </CardContent>
        </Card>
      </div>
      <Tabs defaultValue="used">
        <TabsList>
          <TabsTrigger value="used">Used ({used.length})</TabsTrigger>
          <TabsTrigger value="left">Left out ({left.length})</TabsTrigger>
        </TabsList>
        <TabsContent className="space-y-2" value="used">
          {used.length ? (
            used.map((m) => <MentionCard key={m.id} m={m} />)
          ) : (
            <p className="text-muted-foreground text-sm">No mention carried weight.</p>
          )}
        </TabsContent>
        <TabsContent className="space-y-2" value="left">
          {left.length ? (
            left.map((m) => <MentionCard key={m.id} m={m} />)
          ) : (
            <p className="text-muted-foreground text-sm">Nothing was left out.</p>
          )}
        </TabsContent>
      </Tabs>
    </>
  );
}

function MentionCard({ m }: { m: Mention }) {
  return (
    <Card size="sm">
      <CardContent className="space-y-2 text-sm">
        <div className="flex flex-wrap items-center gap-2">
          <a
            className="cursor-pointer text-muted-foreground text-xs hover:underline"
            href={m.url}
            rel="noreferrer"
            target="_blank"
          >
            r/{m.subreddit} · {m.posted_at.slice(0, 10)}
          </a>
          {m.rating !== null ? <Badge variant="secondary">rating {fmt(m.rating)}</Badge> : null}
          {m.flags?.sarcasm ? <Badge variant="outline">sarcasm</Badge> : null}
          {m.flags?.promotional ? <Badge variant="destructive">promotional</Badge> : null}
          {m.flags?.is_question ? <Badge variant="outline">question</Badge> : null}
          {m.flags && !m.flags.first_hand ? <Badge variant="outline">not first-hand</Badge> : null}
          {m.flags && m.flags.language !== "en" ? (
            <Badge variant="outline">
              {m.flags.language}
              {m.flags.transliterated ? " (transliterated)" : ""}
            </Badge>
          ) : null}
          {m.excluded ? <Badge variant="outline">{m.excluded}</Badge> : null}
          <span className="ml-auto">
            <WeightPopover factors={m.factors} weight={m.weight} />
          </span>
        </div>
        <p className="text-muted-foreground">{m.snippet}</p>
        {m.evidence_quote ? (
          <blockquote className="border-l-2 pl-3">
            “{m.evidence_quote}”
            {m.gloss_en && m.gloss_en !== m.evidence_quote ? (
              <span className="block text-muted-foreground text-xs">{m.gloss_en}</span>
            ) : null}
          </blockquote>
        ) : null}
        {m.aspects ? (
          <div className="flex flex-wrap gap-1">
            {ASPECTS.map((a) => {
              const v = m.aspects?.[a];
              return v ? (
                <Badge key={a} title={v.gloss_en || v.quote} variant="outline">
                  {a} {v.score > 0 ? `+${v.score}` : v.score}
                </Badge>
              ) : null;
            })}
          </div>
        ) : null}
      </CardContent>
    </Card>
  );
}
