"use client";

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ThemeProvider } from "next-themes";
import { type ReactNode, useState } from "react";

import { RegionProvider } from "@/components/shell/region-context";
import { Toaster } from "@/components/ui/sonner";
import { TooltipProvider } from "@/components/ui/tooltip";
import { LiveEventsProvider } from "@/hooks/use-live-events";
import { isApiError } from "@/lib/api";

function makeClient() {
  return new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 15_000,
        refetchOnWindowFocus: false,
        retry: (count, error) => {
          // 4xx answers will not change on retry.
          if (isApiError(error) && error.status >= 400 && error.status < 500) {
            return false;
          }
          return count < 2;
        },
      },
    },
  });
}

/** Theme, data cache, live events, region focus, tooltips and toasts. */
export function Providers({ children }: { children: ReactNode }) {
  const [client] = useState(makeClient);
  return (
    <ThemeProvider
      attribute="class"
      defaultTheme="system"
      disableTransitionOnChange
      enableSystem
    >
      <QueryClientProvider client={client}>
        <LiveEventsProvider>
          <RegionProvider>
            <TooltipProvider>
              {children}
              <Toaster richColors />
            </TooltipProvider>
          </RegionProvider>
        </LiveEventsProvider>
      </QueryClientProvider>
    </ThemeProvider>
  );
}
