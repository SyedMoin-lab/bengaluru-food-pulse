import { HugeiconsIcon, type IconSvgElement } from "@hugeicons/react";

import { cn } from "@/lib/utils";

import { PanelMenuButton } from "./panel";

export interface KpiCardProps {
  label: string;
  icon: IconSvgElement;
  /** The number, already formatted. */
  value: string;
  /** Muted text before the value, such as "$". */
  prefix?: string;
  /** Muted text after the value, such as "k" or "h". */
  unit?: string;
  /** One value per day, oldest first, drawn as bars. */
  series: number[];
  /** The bars' fill class, such as "fill-blue-500". */
  tone: string;
  /** The footer's lead-in, such as "Payments increased by". */
  changeLabel: string;
  /** The change itself, such as "+12%". */
  change: string;
  direction: "up" | "down";
  /** Whether the change is good news, which draws it green instead of red. */
  good: boolean;
}

/** Seven bars in a fixed box, scaled between a floor and the series' high. */
function DailyBars({
  values,
  tone,
}: Readonly<{ values: number[]; tone: string }>) {
  const max = Math.max(...values);
  const min = Math.min(...values);
  const bars = values.map((value, index) => {
    const height = 12 + ((value - min) / (max - min || 1)) * 24;
    return { id: `day-${index}`, height, x: index * 9 };
  });

  return (
    <svg aria-hidden="true" className="h-9 w-16 shrink-0" viewBox="0 0 59 36">
      {bars.map((bar) => (
        <rect
          className={tone}
          height={bar.height}
          key={bar.id}
          rx={1}
          width={5}
          x={bar.x}
          y={36 - bar.height}
        />
      ))}
    </svg>
  );
}

/**
 * One key number. Every card has the same three rows, header, value, and
 * footer, with fixed heights and truncated text, so a row of cards lines up.
 */
export function KpiCard({
  label,
  icon,
  value,
  prefix,
  unit,
  series,
  tone,
  changeLabel,
  change,
  direction,
  good,
}: Readonly<KpiCardProps>) {
  return (
    <article className="flex min-w-0 flex-col rounded-xl border bg-muted/60 p-1">
      <header className="flex h-9 items-center gap-2 pr-1 pl-2.5">
        <HugeiconsIcon
          aria-hidden="true"
          className="size-4 shrink-0 text-muted-foreground"
          icon={icon}
        />
        <h3 className="min-w-0 flex-1 truncate font-medium text-sm">{label}</h3>
        <PanelMenuButton label={`More options for ${label}`} />
      </header>

      <div className="flex h-20 items-center justify-between gap-3 rounded-lg border bg-card px-4 shadow-xs">
        <p className="min-w-0 truncate font-mono text-3xl tabular-nums leading-none tracking-tight">
          {prefix ? (
            <span className="mr-1.5 text-lg text-muted-foreground">
              {prefix}
            </span>
          ) : null}
          {value}
          {unit ? (
            <span className="ml-1.5 text-base text-muted-foreground">
              {unit}
            </span>
          ) : null}
        </p>
        <DailyBars tone={tone} values={series} />
      </div>

      <footer className="flex h-9 items-center justify-between gap-2 px-2.5 text-xs">
        <p className="min-w-0 truncate text-muted-foreground">{changeLabel}</p>
        <p className="flex shrink-0 items-center gap-1.5">
          <span
            className={cn(
              "inline-flex items-center gap-1 font-medium font-mono tabular-nums",
              good
                ? "text-emerald-700 dark:text-emerald-400"
                : "text-red-700 dark:text-red-400",
            )}
          >
            <svg
              aria-hidden="true"
              className={cn(
                "size-2 fill-current",
                direction === "down" && "rotate-180",
              )}
              viewBox="0 0 8 8"
            >
              <path d="M4 1L7.5 7H0.5Z" />
            </svg>
            <span className="sr-only">
              {direction === "up" ? "Up" : "Down"}
            </span>
            {change}
          </span>
          <span className="text-muted-foreground">vs last week</span>
        </p>
      </footer>
    </article>
  );
}
