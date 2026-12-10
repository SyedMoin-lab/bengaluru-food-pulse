import { Restaurant01Icon } from "@hugeicons/core-free-icons";
import type { Metadata } from "next";

import { ComingSoon } from "@/components/common/coming-soon";

export const metadata: Metadata = { title: "Restaurants" };

export default function Page() {
  return <ComingSoon endpoints={["GET /api/restaurants", "GET /api/mentions"]} icon={Restaurant01Icon} title="Restaurants" />;
}
