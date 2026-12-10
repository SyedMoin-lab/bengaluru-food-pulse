import {
  Copy01Icon,
  PencilEdit02Icon,
  SecurityWarningIcon,
  UserSearch01Icon,
  WorkflowSquare03Icon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { ReactNode } from "react";

import { Button } from "@/components/ui/button";

import { ControlCard, type ControlCardProps } from "./control-card";
import { ROUTING_RULES } from "./data";
import { Panel } from "./panel";
import { RouteRule } from "./route-rule";
import { SettingRow, ValueChip } from "./value-chip";

const CONTROLS: ControlCardProps[] = [
  {
    title: "Duplicate Check",
    icon: Copy01Icon,
    settings: [
      ["Window", "7 DAYS"],
      ["Match", "EXACT"],
    ],
  },
  {
    title: "Sanctions Screen",
    icon: UserSearch01Icon,
    settings: [
      ["Screening", "ON"],
      ["Match", "STRICT"],
    ],
  },
  {
    title: "Fraud Score",
    icon: SecurityWarningIcon,
    settings: [
      ["Threshold", "0.85"],
      ["Action", "HOLD"],
    ],
  },
];

function PolicySection({
  step,
  title,
  children,
}: Readonly<{ step: number; title: string; children: ReactNode }>) {
  return (
    <section className="flex flex-col gap-2">
      <h4 className="font-mono text-muted-foreground text-xs uppercase tracking-wider">
        {step}. {title}
      </h4>
      {children}
    </section>
  );
}

/**
 * The rules every payment run follows: where payments come from, the checks
 * they pass, and which rail each one is routed to. The content scrolls when
 * it is taller than the column beside it.
 */
export function PolicyPanel({ className }: Readonly<{ className?: string }>) {
  return (
    <Panel
      actions={
        <Button
          className="@2xl:h-7 h-9"
          size="sm"
          type="button"
          variant="outline"
        >
          <HugeiconsIcon aria-hidden="true" icon={PencilEdit02Icon} />
          Edit Policy
        </Button>
      }
      bare
      className={className}
      icon={WorkflowSquare03Icon}
      title="Active Payment Policy"
    >
      <section
        aria-label="Payment policy"
        className="flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto rounded-lg border bg-card p-3 shadow-xs outline-none focus-visible:ring-2 focus-visible:ring-ring"
        // biome-ignore lint/a11y/noNoninteractiveTabindex: the region scrolls, so it takes focus for keyboard scrolling
        tabIndex={0}
      >
        <PolicySection step={1} title="Intake (entry point)">
          <dl className="rounded-lg border bg-muted/40">
            <SettingRow label="Source">
              <span className="truncate font-mono">ap/approved-invoices</span>
              <ValueChip>DAILY</ValueChip>
            </SettingRow>
            <SettingRow label="Approval">
              <ValueChip>Two-person (Strict)</ValueChip>
            </SettingRow>
            <SettingRow label="Payment limit">
              <span className="truncate">per payee per day</span>
              <ValueChip>$50k</ValueChip>
            </SettingRow>
          </dl>
        </PolicySection>

        <PolicySection step={2} title="Pre-checks (controls)">
          <div className="grid @xl:grid-cols-3 gap-2">
            {CONTROLS.map((control) => (
              <ControlCard key={control.title} {...control} />
            ))}
          </div>
        </PolicySection>

        <PolicySection step={3} title="Payment router (decision matrix)">
          <div className="flex flex-col gap-2">
            {ROUTING_RULES.map((rule) => (
              <RouteRule key={rule.id} rule={rule} />
            ))}
          </div>
        </PolicySection>
      </section>
    </Panel>
  );
}
