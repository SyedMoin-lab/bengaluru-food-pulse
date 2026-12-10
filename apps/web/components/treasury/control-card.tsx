import { HugeiconsIcon, type IconSvgElement } from "@hugeicons/react";

import { ValueChip } from "./value-chip";

export interface ControlCardProps {
  title: string;
  icon: IconSvgElement;
  /** Two settings, label then value. */
  settings: [string, string][];
}

/** One check every payment passes before release, with its two settings. */
export function ControlCard({
  title,
  icon,
  settings,
}: Readonly<ControlCardProps>) {
  return (
    <article className="flex h-full min-w-0 flex-col rounded-lg border bg-muted/40 p-1">
      <h5 className="flex h-8 items-center gap-1.5 px-2 font-medium text-xs">
        <HugeiconsIcon
          aria-hidden="true"
          className="size-3.5 shrink-0 text-muted-foreground"
          icon={icon}
        />
        <span className="truncate">{title}</span>
      </h5>
      <dl className="flex flex-1 flex-col rounded-md border bg-card">
        {settings.map(([label, value]) => (
          <div
            className="flex h-9 items-center justify-between gap-2 px-2 text-[11px]"
            key={label}
          >
            <dt className="truncate text-muted-foreground">{label}:</dt>
            <dd>
              <ValueChip>{value}</ValueChip>
            </dd>
          </div>
        ))}
      </dl>
    </article>
  );
}
