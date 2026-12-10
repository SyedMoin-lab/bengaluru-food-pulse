import { type ReactNode, Suspense } from "react";

import { AppRail } from "./app-rail";
import { AppTopBar } from "./app-top-bar";

/**
 * The frame every page sits in, from the Treasury dashboard's layout: top bar
 * across, the rail on the left, the page on the right. Widths follow the
 * frame's own container, like the Treasury block.
 */
export function AppShell({ children }: { children: ReactNode }) {
  return (
    <div className="@container flex min-h-svh w-full flex-col bg-background text-foreground">
      <Suspense fallback={<div className="h-14 shrink-0" />}>
        <AppTopBar />
      </Suspense>
      <div className="flex min-w-0 flex-1">
        <Suspense
          fallback={<div className="@2xl:block @6xl:w-52 hidden w-14 shrink-0" />}
        >
          <AppRail />
        </Suspense>
        <main className="flex min-w-0 flex-1 flex-col @xl:gap-3 gap-2 @xl:px-3 px-2 @xl:pb-3 pb-2 @2xl:pl-0">
          {/* Pages read the URL (params, search params) on the client; with
              cacheComponents that needs a Suspense boundary above them. */}
          <Suspense fallback={<PageFallback />}>{children}</Suspense>
        </main>
      </div>
    </div>
  );
}

function PageFallback() {
  return (
    <div className="flex flex-col gap-3" role="status">
      <span className="sr-only">Loading</span>
      <div className="h-10 w-48 animate-pulse rounded-lg bg-muted" />
      <div className="h-64 animate-pulse rounded-xl bg-muted/60" />
    </div>
  );
}

/** A page's title row, in the Treasury view-bar's spacing. */
export function PageHeader({
  title,
  description,
  actions,
}: {
  title: string;
  description?: ReactNode;
  actions?: ReactNode;
}) {
  return (
    <div className="flex min-h-10 flex-wrap items-center gap-2">
      <div className="min-w-0 flex-1">
        <h1 className="truncate font-semibold text-lg tracking-tight">{title}</h1>
        {description ? (
          <p className="truncate text-muted-foreground text-sm">{description}</p>
        ) : null}
      </div>
      {actions ? <div className="flex shrink-0 items-center gap-2">{actions}</div> : null}
    </div>
  );
}
