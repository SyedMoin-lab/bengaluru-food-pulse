import {
  ArrowLeft01Icon,
  ArrowRight01Icon,
  Coins01Icon,
  Notification03Icon,
  PlusSignIcon,
  Search01Icon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

import { TreasuryRailMenu } from "./rail";

/**
 * The logo over the rail, history buttons, and the breadcrumb on the left;
 * search, notifications, and the main action on the right. When the rail is
 * hidden, a menu button takes the history buttons' place and the breadcrumb
 * keeps only the page title.
 */
export function TreasuryTopBar() {
  return (
    <header className="flex h-14 shrink-0 items-center gap-2 @xl:px-3 px-2 @2xl:pl-0">
      <div className="flex @2xl:w-14 shrink-0 justify-center">
        <span className="grid size-8 place-items-center rounded-lg bg-foreground text-background">
          <HugeiconsIcon
            aria-hidden="true"
            className="size-4.5"
            icon={Coins01Icon}
            strokeWidth={2}
          />
        </span>
      </div>

      <TreasuryRailMenu />

      <div className="@2xl:flex hidden items-center gap-1">
        <Button
          aria-label="Back"
          size="icon-sm"
          type="button"
          variant="secondary"
        >
          <HugeiconsIcon aria-hidden="true" icon={ArrowLeft01Icon} />
        </Button>
        <Button
          aria-label="Forward"
          className="text-muted-foreground"
          disabled
          size="icon-sm"
          type="button"
          variant="ghost"
        >
          <HugeiconsIcon aria-hidden="true" icon={ArrowRight01Icon} />
        </Button>
      </div>

      <nav
        aria-label="Breadcrumb"
        className="@2xl:ml-2 flex min-w-0 items-center gap-1.5 text-sm"
      >
        <span className="@2xl:inline hidden truncate text-muted-foreground">
          Payment Runs
        </span>
        <HugeiconsIcon
          aria-hidden="true"
          className="@2xl:inline hidden size-3.5 shrink-0 text-muted-foreground"
          icon={ArrowRight01Icon}
        />
        <span aria-current="page" className="truncate font-medium">
          Vendor Payouts
        </span>
      </nav>

      <div className="ml-auto flex shrink-0 items-center gap-2">
        <div className="relative @4xl:block hidden">
          <HugeiconsIcon
            aria-hidden="true"
            className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground"
            icon={Search01Icon}
          />
          <Input
            aria-label="Search payments"
            className="h-8 w-56 bg-muted/50 pl-8 text-xs"
            placeholder="Search..."
            type="search"
          />
        </div>
        <Button
          aria-label="Notifications"
          className="@2xl:size-8 size-9"
          size="icon-sm"
          type="button"
          variant="secondary"
        >
          <HugeiconsIcon aria-hidden="true" icon={Notification03Icon} />
        </Button>
        {/* Icon only on the narrowest phones; the label stays for screen readers. */}
        <Button className="@2xl:h-8 h-9" size="sm" type="button">
          <HugeiconsIcon aria-hidden="true" icon={PlusSignIcon} />
          <span className="sr-only @sm:not-sr-only">New Run</span>
        </Button>
      </div>
    </header>
  );
}
