import { ASPECTS, type AspectName, fmt, type Mention } from "@/lib/data";

/**
 * One horizontal bar per aspect on the 0–5 scale. The tick at 2.5 is "neutral"
 * (an aspect reading of 0); the count is how many used mentions spoke to it.
 */
export function AspectChart({
  aspects,
  mentions,
}: {
  aspects: Record<AspectName, number | null>;
  mentions: Mention[];
}) {
  return (
    <ul aria-label="Aspect ratings on 0 to 5" className="space-y-2 text-sm">
      {ASPECTS.map((a) => {
        const v = aspects[a];
        const n = mentions.filter((m) => m.aspects?.[a]).length;
        return (
          <li className="grid grid-cols-[6.5rem_1fr_2.5rem] items-center gap-2" key={a}>
            <span className="text-muted-foreground capitalize">
              {a}
              <span className="ml-1 text-xs">({n})</span>
            </span>
            <div className="relative h-2.5 rounded-full bg-muted">
              {v !== null ? (
                <div
                  className="absolute inset-y-0 left-0 rounded-full bg-primary"
                  style={{ width: `${(Math.min(5, Math.max(0, v)) / 5) * 100}%` }}
                />
              ) : null}
              <div
                aria-hidden
                className="absolute -inset-y-0.5 left-1/2 w-px bg-foreground/40"
                title="neutral (2.5)"
              />
            </div>
            <span className="text-right tabular-nums">{fmt(v)}</span>
          </li>
        );
      })}
    </ul>
  );
}
