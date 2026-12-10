import { PlayCircleIcon } from "@hugeicons/core-free-icons";
import type { Metadata } from "next";

import { ComingSoon } from "@/components/common/coming-soon";

export const metadata: Metadata = { title: "Run" };

export default function Page() {
  return <ComingSoon endpoints={["GET /api/runs/{id}", "GET /api/runs/{id}/jobs", "GET /api/events"]} icon={PlayCircleIcon} title="Run" />;
}
