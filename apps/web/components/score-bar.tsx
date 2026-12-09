import type { ScoreResult } from "@/lib/data";
import { fmt } from "@/lib/data";

/** The score and its 80% interval on a 0–5 track. */
export function ScoreBar({ result }: { result: ScoreResult }) {
  if (result.score === null || result.low === null || result.high === null) {
    return <span className="text-muted-foreground text-sm">not enough data</span>;
  }
  const pct = (v: number) => `${(Math.min(5, Math.max(0, v)) / 5) * 100}%`;
  return (
    <div className="flex items-center gap-3">
      <span className="w-10 font-semibold tabular-nums">{fmt(result.score)}</span>
      <div
        aria-label={`80% interval ${fmt(result.low)} to ${fmt(result.high)} on 0 to 5`}
        className="relative h-2 w-40 rounded-full bg-muted"
        role="img"
      >
        <div
          className="absolute top-0 h-2 rounded-full bg-primary/30"
          style={{ left: pct(result.low), width: `calc(${pct(result.high)} - ${pct(result.low)})` }}
        />
        <div
          className="absolute -top-0.5 h-3 w-1 rounded-full bg-primary"
          style={{ left: `calc(${pct(result.score)} - 2px)` }}
        />
      </div>
      <span className="text-muted-foreground text-xs tabular-nums">
        {fmt(result.low)}–{fmt(result.high)}
      </span>
    </div>
  );
}
