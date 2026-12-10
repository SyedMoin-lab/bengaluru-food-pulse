"use client";

import {
  Activity01Icon,
  AiMagicIcon,
  ArrowDown01Icon,
  ArrowRight01Icon,
  ComputerIcon,
  Location01Icon,
  Moon02Icon,
  Search01Icon,
  Sun03Icon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { usePathname, useRouter, useSearchParams } from "next/navigation";
import { useTheme } from "next-themes";
import { type FormEvent, useState, useSyncExternalStore } from "react";

import { Button, buttonVariants } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { type LiveStatus, useLiveStatus } from "@/hooks/use-live-events";
import { cn } from "@/lib/utils";

import { AppRailMenu } from "./app-rail";
import { navItemFor } from "./nav";
import { useRegion } from "./region-context";

const LIVE_LABEL: Record<LiveStatus, string> = {
  open: "Live updates on",
  connecting: "Connecting to live updates",
  reconnecting: "Live updates reconnecting",
};

function LiveDot() {
  const status = useLiveStatus();
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <span
            aria-label={LIVE_LABEL[status]}
            className="grid size-8 place-items-center"
            role="img"
          />
        }
      >
        <span
          className={cn(
            "size-2 rounded-full",
            status === "open" && "bg-emerald-500",
            status === "connecting" && "animate-pulse bg-amber-500",
            status === "reconnecting" && "animate-pulse bg-red-500",
          )}
        />
      </TooltipTrigger>
      <TooltipContent>{LIVE_LABEL[status]}</TooltipContent>
    </Tooltip>
  );
}

/** The region focus menu: all regions, or one country, state, city or locality. */
function RegionSwitcher() {
  const { regionId, region, regions, setRegionId } = useRegion();
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        aria-label="Region focus"
        className={cn(
          buttonVariants({ size: "sm", variant: "secondary" }),
          "@2xl:h-8 h-9 max-w-48 gap-1.5",
        )}
      >
        <HugeiconsIcon
          aria-hidden="true"
          className="text-muted-foreground"
          icon={Location01Icon}
        />
        <span className="truncate">{region?.name ?? "All regions"}</span>
        <HugeiconsIcon
          aria-hidden="true"
          className="text-muted-foreground"
          icon={ArrowDown01Icon}
        />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="max-h-96 w-64">
        <DropdownMenuGroup>
          <DropdownMenuLabel>Region focus</DropdownMenuLabel>
          <DropdownMenuRadioGroup
            onValueChange={(value) =>
              setRegionId(value === "all" ? null : Number(value))
            }
            value={regionId === null ? "all" : String(regionId)}
          >
            <DropdownMenuRadioItem value="all">All regions</DropdownMenuRadioItem>
            <DropdownMenuSeparator />
            {regions.map((r) => (
              <DropdownMenuRadioItem key={r.id} value={String(r.id)}>
                <span
                  className="truncate"
                  style={{ paddingLeft: `${r.depth * 0.75}rem` }}
                >
                  {r.name}
                </span>
                <span className="ml-auto text-muted-foreground text-xs">
                  {r.level}
                </span>
              </DropdownMenuRadioItem>
            ))}
          </DropdownMenuRadioGroup>
        </DropdownMenuGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/** Searches item text (GET /api/items?q=) from anywhere. */
function GlobalSearch() {
  const params = useSearchParams();
  const pathname = usePathname();
  const q = pathname === "/items" ? (params.get("q") ?? "") : "";
  // Keyed on the URL query so the box shows the search the page is showing.
  return <GlobalSearchForm initial={q} key={q} />;
}

function GlobalSearchForm({ initial }: { initial: string }) {
  const router = useRouter();
  const [text, setText] = useState(initial);

  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const q = text.trim();
    router.push(q ? `/items?q=${encodeURIComponent(q)}` : "/items");
  };

  return (
    <form className="relative @4xl:block hidden" onSubmit={submit} role="search">
      <HugeiconsIcon
        aria-hidden="true"
        className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground"
        icon={Search01Icon}
      />
      <Input
        aria-label="Search items"
        className="h-8 w-60 bg-muted/50 pl-8 text-xs"
        onChange={(event) => setText(event.target.value)}
        placeholder="Search items, e.g. biryani"
        type="search"
        value={text}
      />
    </form>
  );
}

const noSubscribe = () => () => {};

/** False during SSR and hydration, true after; no effect needed. */
function useHydrated() {
  return useSyncExternalStore(
    noSubscribe,
    () => true,
    () => false,
  );
}

function ThemeToggle() {
  const { theme, setTheme } = useTheme();
  const mounted = useHydrated();
  const current = mounted ? (theme ?? "system") : "system";
  const icon =
    current === "dark" ? Moon02Icon : current === "light" ? Sun03Icon : ComputerIcon;
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        aria-label="Theme"
        className={cn(
          buttonVariants({ size: "icon-sm", variant: "secondary" }),
          "@2xl:size-8 size-9",
        )}
      >
        <HugeiconsIcon aria-hidden="true" icon={icon} />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-36">
        <DropdownMenuRadioGroup onValueChange={setTheme} value={current}>
          <DropdownMenuRadioItem value="light">
            <HugeiconsIcon aria-hidden="true" icon={Sun03Icon} />
            Light
          </DropdownMenuRadioItem>
          <DropdownMenuRadioItem value="dark">
            <HugeiconsIcon aria-hidden="true" icon={Moon02Icon} />
            Dark
          </DropdownMenuRadioItem>
          <DropdownMenuRadioItem value="system">
            <HugeiconsIcon aria-hidden="true" icon={ComputerIcon} />
            System
          </DropdownMenuRadioItem>
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/**
 * The top bar, adapted from the Treasury top bar: the logo over the rail and
 * the breadcrumb on the left; region focus, search, live status and theme on
 * the right.
 */
export function AppTopBar() {
  const pathname = usePathname();
  const router = useRouter();
  const section = navItemFor(pathname);
  const sub = section && pathname !== section.href ? pathname.slice(section.href.length + 1) : "";

  return (
    <header className="flex h-14 shrink-0 items-center gap-2 @xl:px-3 px-2 @2xl:pl-0">
      <div className="flex @2xl:w-14 @6xl:w-52 @6xl:justify-start @6xl:px-3.5 shrink-0 justify-center">
        <button
          aria-label="Food Pulse overview"
          className="flex cursor-pointer items-center gap-2"
          onClick={() => router.push("/")}
          type="button"
        >
          <span className="grid size-8 place-items-center rounded-lg bg-foreground text-background">
            <HugeiconsIcon
              aria-hidden="true"
              className="size-4.5"
              icon={Activity01Icon}
              strokeWidth={2}
            />
          </span>
          <span className="@6xl:inline hidden font-semibold text-sm">
            Food Pulse
          </span>
        </button>
      </div>

      <AppRailMenu />

      <nav
        aria-label="Breadcrumb"
        className="@2xl:ml-2 flex min-w-0 items-center gap-1.5 text-sm"
      >
        <span
          aria-current={sub ? undefined : "page"}
          className={cn("truncate", sub ? "text-muted-foreground" : "font-medium")}
        >
          {section?.label ?? "Food Pulse"}
        </span>
        {sub ? (
          <>
            <HugeiconsIcon
              aria-hidden="true"
              className="size-3.5 shrink-0 text-muted-foreground"
              icon={ArrowRight01Icon}
            />
            <span aria-current="page" className="truncate font-medium">
              {decodeURIComponent(sub)}
            </span>
          </>
        ) : null}
      </nav>

      <div className="ml-auto flex shrink-0 items-center gap-2">
        <GlobalSearch />
        <RegionSwitcher />
        <LiveDot />
        <ThemeToggle />
        <Button
          className="@2xl:h-8 h-9"
          onClick={() => router.push("/prompt")}
          size="sm"
          type="button"
        >
          <HugeiconsIcon aria-hidden="true" icon={AiMagicIcon} />
          <span className="sr-only @sm:not-sr-only">New prompt</span>
        </Button>
      </div>
    </header>
  );
}
