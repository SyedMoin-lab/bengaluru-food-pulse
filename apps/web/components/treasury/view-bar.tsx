"use client";

import {
  ArrowDown01Icon,
  CheckListIcon,
  DashboardSquare01Icon,
  File01Icon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon, type IconSvgElement } from "@hugeicons/react";
import { useState } from "react";

import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

const VIEWS: { icon: IconSvgElement; label: string }[] = [
  { icon: DashboardSquare01Icon, label: "Overview" },
  { icon: CheckListIcon, label: "Reconciliation" },
  { icon: File01Icon, label: "Audit Log" },
];

/**
 * The page's views on the left and the reporting period on the right. On
 * phones the two stack, each the full width, with the views split evenly.
 */
export function TreasuryViewBar() {
  const [view, setView] = useState("Overview");

  return (
    <div className="flex @xl:flex-row flex-col @xl:items-center @xl:justify-between gap-2">
      <nav
        aria-label="Views"
        className="flex items-center gap-0.5 rounded-lg border bg-muted/60 p-0.5"
      >
        {VIEWS.map(({ icon, label }) => {
          const current = view === label;
          return (
            <button
              aria-current={current ? "page" : undefined}
              className={cn(
                "flex @2xl:h-7 h-9 @xl:flex-none flex-1 items-center justify-center gap-1.5 rounded-md @xl:px-2.5 px-2 text-xs outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring",
                current
                  ? "bg-card font-medium text-foreground shadow-xs ring-1 ring-border"
                  : "text-muted-foreground hover:text-foreground",
              )}
              key={label}
              onClick={() => setView(label)}
              type="button"
            >
              {/* Under 336px the labels need the icons' room. */}
              <HugeiconsIcon
                aria-hidden="true"
                className="@max-[21rem]:hidden size-3.5"
                icon={icon}
              />
              {label}
            </button>
          );
        })}
      </nav>

      <Button
        className="@2xl:h-8 h-9 @xl:justify-center justify-between"
        size="sm"
        type="button"
        variant="outline"
      >
        Last 7 Days
        <HugeiconsIcon
          aria-hidden="true"
          className="text-muted-foreground"
          icon={ArrowDown01Icon}
        />
      </Button>
    </div>
  );
}
