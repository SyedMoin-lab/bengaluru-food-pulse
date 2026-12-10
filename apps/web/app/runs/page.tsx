import { PlayCircleIcon } from "@hugeicons/core-free-icons";
import type { Metadata } from "next";

import { ComingSoon } from "@/components/common/coming-soon";

export const metadata: Metadata = { title: "Runs" };

export default function Page() {
  return <ComingSoon endpoints={["GET /api/runs"]} icon={PlayCircleIcon} title="Runs" />;
}
