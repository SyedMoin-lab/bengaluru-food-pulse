import { cn } from "@/lib/utils";

import type { RoutingRule, RulePriority } from "./data";
import { PanelMenuButton } from "./panel";
import { SettingRow, ValueChip } from "./value-chip";

const PRIORITY: Record<RulePriority, { label: string; className: string }> = {
  high: {
    label: "High",
    className: "border-red-500/25 bg-red-500/10 text-red-700 dark:text-red-400",
  },
  medium: {
    label: "Medium",
    className:
      "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-400",
  },
  low: {
    label: "Low",
    className: "border-border bg-muted text-muted-foreground",
  },
};

/** "[", ",", and "==" between the condition's chips. */
function Token({ children }: Readonly<{ children: string }>) {
  return <span className="text-muted-foreground">{children}</span>;
}

/** One routing rule: its condition, and where matching payments go. */
export function RouteRule({ rule }: Readonly<{ rule: RoutingRule }>) {
  const priority = PRIORITY[rule.priority];
  const condition = `If ${rule.field} ${rule.operator} ${rule.values.join(" or ")}`;

  return (
    <article className="rounded-lg border bg-muted/40 p-1">
      <header className="flex h-9 items-center gap-2 pr-0.5 pl-2 text-sm">
        <h5 className="flex items-center gap-2">
          Rule
          <ValueChip>{rule.id}</ValueChip>
        </h5>
        <span aria-hidden="true" className="text-muted-foreground">
          •
        </span>
        <span
          className={cn(
            "inline-flex h-6 items-center rounded-md border px-2 font-medium text-xs",
            priority.className,
          )}
        >
          {priority.label}
          <span className="sr-only"> priority</span>
        </span>
        <div className="ml-auto">
          <PanelMenuButton label={`More options for rule ${rule.id}`} />
        </div>
      </header>

      <div className="rounded-md border bg-card p-1">
        <p className="m-1 flex flex-wrap items-center gap-1.5 rounded-md border bg-muted/40 px-3 py-2 font-mono text-xs">
          <span className="sr-only">{condition}</span>
          <span aria-hidden="true" className="contents">
            <span className="mr-1 text-muted-foreground">IF</span>
            <Token>[</Token>
            <ValueChip>{rule.field}</ValueChip>
            <Token>]</Token>
            <Token>{rule.operator}</Token>
            <Token>[</Token>
            {rule.values.map((value, index) => (
              <span className="contents" key={value}>
                {index > 0 ? <Token>,</Token> : null}
                <ValueChip>{value}</ValueChip>
              </span>
            ))}
            <Token>]</Token>
          </span>
        </p>
        <dl>
          <SettingRow label="Route to">
            <ValueChip>{rule.routeTo}</ValueChip>
          </SettingRow>
          <SettingRow label="Cutoff">
            <ValueChip>{rule.cutoff}</ValueChip>
          </SettingRow>
          <SettingRow label="Max amount">
            <ValueChip>{rule.maxAmount}</ValueChip>
          </SettingRow>
        </dl>
      </div>
    </article>
  );
}
