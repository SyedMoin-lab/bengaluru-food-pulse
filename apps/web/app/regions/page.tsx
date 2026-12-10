import { MapsLocation01Icon } from "@hugeicons/core-free-icons";
import type { Metadata } from "next";

import { ComingSoon } from "@/components/common/coming-soon";

export const metadata: Metadata = { title: "Regions" };

export default function Page() {
  return <ComingSoon endpoints={["GET /api/regions"]} icon={MapsLocation01Icon} title="Regions" />;
}
