import { AiMagicIcon } from "@hugeicons/core-free-icons";
import type { Metadata } from "next";

import { ComingSoon } from "@/components/common/coming-soon";

export const metadata: Metadata = { title: "Prompt" };

export default function Page() {
  return <ComingSoon endpoints={["POST /api/prompts/plan", "POST /api/prompts/{runId}/approve"]} icon={AiMagicIcon} title="Prompt" />;
}
