import { Settings02Icon } from "@hugeicons/core-free-icons";
import type { Metadata } from "next";

import { ComingSoon } from "@/components/common/coming-soon";

export const metadata: Metadata = { title: "Settings" };

export default function Page() {
  return <ComingSoon endpoints={["GET /api/quotas", "GET /api/budget"]} icon={Settings02Icon} title="Settings" />;
}
