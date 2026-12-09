"use client";

import { Menu01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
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
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";

import { NAV_FOOTER, NAV_GROUPS, type NavItem, navItemFor } from "./nav";

function RailLink({
  item,
  current,
}: Readonly<{ item: NavItem; current: boolean }>) {
  const link = (
    <Link
      aria-current={current ? "page" : undefined}
      className={cn(
        "flex h-9 cursor-pointer items-center gap-2.5 rounded-lg outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring",
        "@6xl:w-full @6xl:justify-start @6xl:px-2.5 w-9 justify-center",
        current
          ? "bg-muted font-medium text-foreground ring-1 ring-border"
          : "text-muted-foreground hover:bg-muted/70 hover:text-foreground",
      )}
      href={item.href}
    >
      <HugeiconsIcon
        aria-hidden="true"
        className="size-4.5 shrink-0"
        icon={item.icon}
      />
      <span className="@6xl:inline hidden truncate text-sm">{item.label}</span>
      <span className="sr-only @6xl:hidden">{item.label}</span>
    </Link>
  );
  return (
    <Tooltip>
      <TooltipTrigger render={link} />
      <TooltipContent className="@6xl:hidden" side="right">
        {item.label}
      </TooltipContent>
    </Tooltip>
  );
}

/**
 * The side navigation, adapted from the Treasury rail: icons only from 672px,
 * icons with labels from 1152px. Narrower, AppRailMenu holds the same items.
 */
export function AppRail() {
  const pathname = usePathname();
  const active = navItemFor(pathname)?.href;
  return (
    <nav
      aria-label="Bengaluru Food Pulse"
      className="@2xl:flex @6xl:w-52 @6xl:items-stretch @6xl:px-2 hidden w-14 shrink-0 flex-col items-center gap-3 pt-1 pb-3"
    >
      {NAV_GROUPS.map((group) => (
        <div
          className="flex flex-col items-center gap-1 border-t pt-3 first:border-0 first:pt-0 @6xl:items-stretch"
          key={group[0]?.href}
        >
          {group.map((item) => (
            <RailLink
              current={item.href === active}
              item={item}
              key={item.href}
            />
          ))}
        </div>
      ))}
      <div className="mt-auto flex flex-col items-center gap-1 @6xl:items-stretch">
        {NAV_FOOTER.map((item) => (
          <RailLink
            current={item.href === active}
            item={item}
            key={item.href}
          />
        ))}
      </div>
    </nav>
  );
}

/** The navigation in a menu, for the top bar when the rail is hidden. */
export function AppRailMenu() {
  const pathname = usePathname();
  const router = useRouter();
  const active = navItemFor(pathname)?.href;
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
        {[...NAV_GROUPS, NAV_FOOTER].map((group, index) => (
          <Fragment key={group[0]?.href}>
            {index > 0 ? <DropdownMenuSeparator /> : null}
            <DropdownMenuGroup>
              {group.map((item) => {
                const current = item.href === active;
                return (
                  <DropdownMenuItem
                    aria-current={current ? "page" : undefined}
                    className={cn("h-9", current && "bg-muted font-medium")}
                    key={item.href}
                    onClick={() => router.push(item.href)}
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
