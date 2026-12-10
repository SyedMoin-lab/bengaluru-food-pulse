import {
  BankIcon,
  ChartBarLineIcon,
  Database01Icon,
  FlowConnectionIcon,
  Invoice01Icon,
  Menu01Icon,
  Settings01Icon,
  Shield01Icon,
  UserCircleIcon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon, type IconSvgElement } from "@hugeicons/react";
import { Fragment } from "react";

import { buttonVariants } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { cn } from "@/lib/utils";

interface RailItem {
  icon: IconSvgElement;
  label: string;
}

const RAIL_GROUPS: RailItem[][] = [
  [
    { icon: FlowConnectionIcon, label: "Payment runs" },
    { icon: Invoice01Icon, label: "Invoices" },
    { icon: BankIcon, label: "Bank accounts" },
    { icon: ChartBarLineIcon, label: "Reports" },
  ],
  [
    { icon: Shield01Icon, label: "Controls" },
    { icon: Database01Icon, label: "General ledger" },
  ],
];

const FOOTER_ITEMS: RailItem[] = [
  { icon: Settings01Icon, label: "Settings" },
  { icon: UserCircleIcon, label: "Your profile" },
];

function RailButton({
  icon,
  label,
  current = false,
}: Readonly<RailItem & { current?: boolean }>) {
  return (
    <button
      aria-current={current ? "page" : undefined}
      aria-label={label}
      className={cn(
        "grid size-9 place-items-center rounded-lg outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring",
        current
          ? "bg-muted text-foreground ring-1 ring-border"
          : "text-muted-foreground hover:bg-muted/70 hover:text-foreground",
      )}
      type="button"
    >
      <HugeiconsIcon aria-hidden="true" className="size-4.5" icon={icon} />
    </button>
  );
}

export interface TreasuryRailProps {
  /** The label of the item shown as the current page. */
  active?: string;
}

/**
 * An icon-only side navigation, with settings and the profile at the bottom.
 * It shows from 672px; narrower, TreasuryRailMenu holds the same items.
 */
export function TreasuryRail({ active = "Payment runs" }: TreasuryRailProps) {
  return (
    <nav
      aria-label="Finance"
      className="@2xl:flex hidden w-14 shrink-0 flex-col items-center gap-3 pt-1 pb-3"
    >
      {RAIL_GROUPS.map((group) => (
        <div
          className="flex flex-col items-center gap-1 border-t pt-3 first:border-0 first:pt-0"
          key={group[0]?.label}
        >
          {group.map((item) => (
            <RailButton
              current={item.label === active}
              key={item.label}
              {...item}
            />
          ))}
        </div>
      ))}
      <div className="mt-auto flex flex-col items-center gap-1">
        {FOOTER_ITEMS.map((item) => (
          <RailButton key={item.label} {...item} />
        ))}
      </div>
    </nav>
  );
}

/** The rail's items in a menu, for the top bar when the rail is hidden. */
export function TreasuryRailMenu({
  active = "Payment runs",
}: Readonly<TreasuryRailProps>) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        aria-label="Open menu"
        className={cn(
          buttonVariants({ size: "icon", variant: "secondary" }),
          "@2xl:hidden",
        )}
      >
        <HugeiconsIcon aria-hidden="true" icon={Menu01Icon} />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="w-52">
        {[...RAIL_GROUPS, FOOTER_ITEMS].map((group, index) => (
          <Fragment key={group[0]?.label}>
            {index > 0 ? <DropdownMenuSeparator /> : null}
            <DropdownMenuGroup>
              {group.map((item) => {
                const current = item.label === active;
                return (
                  <DropdownMenuItem
                    aria-current={current ? "page" : undefined}
                    className={cn("h-9", current && "bg-muted font-medium")}
                    key={item.label}
                  >
                    <HugeiconsIcon
                      aria-hidden="true"
                      className="text-muted-foreground"
                      icon={item.icon}
                    />
                    {item.label}
                  </DropdownMenuItem>
                );
              })}
            </DropdownMenuGroup>
          </Fragment>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
