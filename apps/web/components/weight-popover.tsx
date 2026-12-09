"use client";

import { InformationCircleIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";

import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import type { Factors } from "@/lib/data";

const ROWS: { key: keyof Factors; label: string; help: string }[] = [
  { key: "resolution", label: "Resolution", help: "how sure the mention means this restaurant" },
  { key: "extraction", label: "Extraction", help: "the model's confidence in its reading" },
  { key: "first_hand", label: "First-hand", help: "1 ate there, 0.5 hearsay, 0.3 a question" },
  { key: "promo", label: "Promotional", help: "0.1 for ads and promos" },
  { key: "duplicate", label: "Duplicate", help: "0 for a copy of an earlier post" },
  { key: "author_cap", label: "Author cap", help: "1, 0.5, 0.25 for one author's 1st, 2nd, 3rd+ post" },
  { key: "recency", label: "Recency", help: "halves every 12 months" },
];

/** "Why this weight": the factors whose product is the mention's weight. */
export function WeightPopover({ factors, weight }: { factors: Factors; weight: number }) {
  return (
    <Popover>
      <PopoverTrigger
        aria-label="Why this weight"
        className="inline-flex cursor-pointer items-center gap-1 rounded-md border px-2 py-0.5 text-xs tabular-nums hover:bg-muted"
      >
        weight {weight.toFixed(3)}
        <HugeiconsIcon aria-hidden="true" className="size-3.5" icon={InformationCircleIcon} />
      </PopoverTrigger>
      <PopoverContent align="end" className="w-80">
        <p className="mb-2 font-medium text-sm">Why this weight</p>
        <table className="w-full text-xs">
          <tbody>
            {ROWS.map((r) => (
              <tr className="border-b last:border-0" key={r.key}>
                <td className="py-1 pr-2">
                  <div>{r.label}</div>
                  <div className="text-muted-foreground">{r.help}</div>
                </td>
                <td className="py-1 text-right tabular-nums">×{factors[r.key].toFixed(3)}</td>
              </tr>
            ))}
            <tr>
              <td className="pt-2 font-medium">Weight</td>
              <td className="pt-2 text-right font-medium tabular-nums">{weight.toFixed(3)}</td>
            </tr>
          </tbody>
        </table>
      </PopoverContent>
    </Popover>
  );
}
