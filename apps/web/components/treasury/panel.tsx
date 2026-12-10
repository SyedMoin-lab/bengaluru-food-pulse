import { MoreHorizontalIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon, type IconSvgElement } from "@hugeicons/react";
import type { ReactNode } from "react";

import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

/** The "more" button in panel and card headers, a larger target on phones. */
export function PanelMenuButton({ label }: Readonly<{ label: string }>) {
  return (
    <Button
      aria-label={label}
      className="@2xl:size-8 size-9 text-muted-foreground"
      size="icon-sm"
      type="button"
      variant="ghost"
    >
      <HugeiconsIcon aria-hidden="true" icon={MoreHorizontalIcon} />
    </Button>
  );
}

export interface PanelProps {
  title: string;
  icon: IconSvgElement;
  /** Controls on the right of the header row. */
  actions?: ReactNode;
  /** Leaves out the inner card, for content that draws its own. */
  bare?: boolean;
  className?: string;
  children: ReactNode;
}

/**
 * Every Treasury section uses this shape: a gray card with an icon and title
 * row, holding a white card with the content.
 */
export function Panel({
  title,
  icon,
  actions,
  bare = false,
  className,
  children,
}: Readonly<PanelProps>) {
  return (
    <section
      className={cn(
        "flex min-w-0 flex-col rounded-xl border bg-muted/60 p-1",
        className,
      )}
    >
      <header className="flex h-10 shrink-0 items-center gap-2 pr-1 pl-2.5">
        <HugeiconsIcon
          aria-hidden="true"
          className="size-4 shrink-0 text-muted-foreground"
          icon={icon}
        />
        <h3 className="min-w-0 flex-1 truncate font-medium text-sm">{title}</h3>
        {actions ? (
          <div className="flex shrink-0 items-center gap-1">{actions}</div>
        ) : null}
      </header>
      {bare ? (
        children
      ) : (
        <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden rounded-lg border bg-card shadow-xs">
          {children}
        </div>
      )}
    </section>
  );
}
