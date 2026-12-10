import { Target02Icon } from "@hugeicons/core-free-icons";
import type { Metadata } from "next";

import { ComingSoon } from "@/components/common/coming-soon";

export const metadata: Metadata = { title: "Targets" };

export default function Page() {
  return <ComingSoon endpoints={["GET /api/targets", "POST /api/targets", "PATCH /api/targets/{id}"]} icon={Target02Icon} title="Targets" />;
}
