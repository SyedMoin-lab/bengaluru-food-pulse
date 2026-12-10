import { File01Icon } from "@hugeicons/core-free-icons";
import type { Metadata } from "next";

import { ComingSoon } from "@/components/common/coming-soon";

export const metadata: Metadata = { title: "Items" };

export default function Page() {
  return <ComingSoon endpoints={["GET /api/items"]} icon={File01Icon} title="Items" />;
}
