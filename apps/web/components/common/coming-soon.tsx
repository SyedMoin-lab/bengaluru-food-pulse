import { HugeiconsIcon, type IconSvgElement } from "@hugeicons/react";

import { PageHeader } from "@/components/shell/app-shell";

/** A placeholder page until its screen lands (UI phase 2). */
export function ComingSoon({
  title,
  icon,
  endpoints,
}: {
  title: string;
  icon: IconSvgElement;
  endpoints: string[];
}) {
  return (
    <>
      <PageHeader title={title} />
      <section className="flex min-h-80 flex-1 flex-col items-center justify-center gap-3 rounded-xl border bg-muted/60 p-6 text-center">
        <span className="grid size-10 place-items-center rounded-lg border bg-card">
          <HugeiconsIcon aria-hidden="true" className="size-5" icon={icon} />
        </span>
        <p className="font-medium text-sm">This screen is being built.</p>
        <p className="max-w-md text-muted-foreground text-sm">
          It will read {endpoints.join(", ")}.
        </p>
      </section>
    </>
  );
}
