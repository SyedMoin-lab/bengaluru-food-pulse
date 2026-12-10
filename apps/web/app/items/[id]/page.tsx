import { File01Icon } from "@hugeicons/core-free-icons";
import type { Metadata } from "next";

import { ComingSoon } from "@/components/common/coming-soon";

export const metadata: Metadata = { title: "Item" };

export default function Page() {
  return <ComingSoon endpoints={["GET /api/items/{id}?view=rendered|structured|sources|raw"]} icon={File01Icon} title="Item" />;
}
