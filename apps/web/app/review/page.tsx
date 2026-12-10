import { TaskDone01Icon } from "@hugeicons/core-free-icons";
import type { Metadata } from "next";

import { ComingSoon } from "@/components/common/coming-soon";

export const metadata: Metadata = { title: "Review queue" };

export default function Page() {
  return <ComingSoon endpoints={["GET /api/review-queue", "PATCH /api/restaurants/{id}"]} icon={TaskDone01Icon} title="Review queue" />;
}
