import {
  AiMagicIcon,
  DashboardSquare01Icon,
  File01Icon,
  MapsLocation01Icon,
  PlayCircleIcon,
  Restaurant01Icon,
  Settings02Icon,
  Target02Icon,
  TaskDone01Icon,
} from "@hugeicons/core-free-icons";
import type { IconSvgElement } from "@hugeicons/react";

export interface NavItem {
  href: string;
  label: string;
  icon: IconSvgElement;
}

/** The sidebar's groups, adapted from the Treasury rail's grouping. */
export const NAV_GROUPS: NavItem[][] = [
  [
    { href: "/", label: "Overview", icon: DashboardSquare01Icon },
    { href: "/prompt", label: "Prompt", icon: AiMagicIcon },
    { href: "/runs", label: "Runs", icon: PlayCircleIcon },
  ],
  [
    { href: "/items", label: "Items", icon: File01Icon },
    { href: "/restaurants", label: "Restaurants", icon: Restaurant01Icon },
    { href: "/review", label: "Review queue", icon: TaskDone01Icon },
  ],
  [
    { href: "/targets", label: "Targets", icon: Target02Icon },
    { href: "/regions", label: "Regions", icon: MapsLocation01Icon },
  ],
];

export const NAV_FOOTER: NavItem[] = [
  { href: "/settings", label: "Settings", icon: Settings02Icon },
];

export const ALL_NAV: NavItem[] = [...NAV_GROUPS.flat(), ...NAV_FOOTER];

/** The nav item a path belongs to ("/runs/12" → Runs). */
export function navItemFor(pathname: string): NavItem | undefined {
  if (pathname === "/") return ALL_NAV[0];
  return ALL_NAV.filter(
    (item) =>
      item.href !== "/" &&
      (pathname === item.href || pathname.startsWith(`${item.href}/`)),
  ).sort((a, b) => b.href.length - a.href.length)[0];
}
