import type { ReactNode } from "react";

import { cn } from "@/lib/utils";

/** A setting's value, in a small mono chip. */
export function ValueChip({
  children,
  className,
}: Readonly<{ children: ReactNode; className?: string }>) {
  return (
    <span
      className={cn(
        "inline-flex h-6 shrink-0 items-center rounded-md border bg-background px-2 font-mono text-[11px] text-foreground",
        className,
      )}
    >
      {children}
    </span>
  );
}

/** A label on the left and its value on the right, one setting per row. */
export function SettingRow({
  label,
  children,
}: Readonly<{ label: string; children: ReactNode }>) {
  return (
    <div className="flex h-10 items-center justify-between gap-3 px-3 text-xs">
      <dt className="shrink-0 text-muted-foreground">{label}:</dt>
      <dd className="flex min-w-0 items-center justify-end gap-2">
        {children}
      </dd>
    </div>
  );
}
