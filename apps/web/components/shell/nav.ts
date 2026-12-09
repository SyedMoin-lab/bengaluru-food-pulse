import { Restaurant01Icon } from "@hugeicons/core-free-icons";
import type { IconSvgElement } from "@hugeicons/react";

export interface NavItem {
  href: string;
  label: string;
  icon: IconSvgElement;
}

/** The sidebar's groups. */
export const NAV_GROUPS: NavItem[][] = [
  [{ href: "/", label: "Restaurants", icon: Restaurant01Icon }],
];

export const NAV_FOOTER: NavItem[] = [];

export const ALL_NAV: NavItem[] = [...NAV_GROUPS.flat(), ...NAV_FOOTER];

/** The nav item a path belongs to ("/restaurants/12" → Restaurants). */
export function navItemFor(pathname: string): NavItem | undefined {
  if (pathname === "/" || pathname.startsWith("/restaurants/")) return ALL_NAV[0];
  return ALL_NAV.filter(
    (item) =>
      item.href !== "/" &&
      (pathname === item.href || pathname.startsWith(`${item.href}/`)),
  ).sort((a, b) => b.href.length - a.href.length)[0];
}
