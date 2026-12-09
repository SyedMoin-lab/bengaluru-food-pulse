"use client";

import {
  Activity01Icon,
  ArrowRight01Icon,
  ComputerIcon,
  Moon02Icon,
  Sun03Icon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { usePathname, useRouter } from "next/navigation";
import { useTheme } from "next-themes";
import { useSyncExternalStore } from "react";

import { buttonVariants } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { cn } from "@/lib/utils";

import { AppRailMenu } from "./app-rail";
import { navItemFor } from "./nav";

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
 * the breadcrumb on the left; the theme menu on the right.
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
          aria-label="Bengaluru Food Pulse home"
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
            Bengaluru Food Pulse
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
          {section?.label ?? "Bengaluru Food Pulse"}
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
        <ThemeToggle />
      </div>
    </header>
  );
}
