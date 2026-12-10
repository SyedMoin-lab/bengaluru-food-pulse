import { DashboardTreasury } from "@/components/dashboard-treasury";
import { ApiStatusBanner } from "@/components/common/api-status-banner";

export default function OverviewPage() {
  return (
    <>
      <ApiStatusBanner />
      <p className="rounded-lg border border-dashed px-3 py-2 text-muted-foreground text-sm">
        Template preview: the Cortexcn Treasury dashboard with its sample data.
        UI phase 2 maps it to live Food Pulse numbers.
      </p>
      <DashboardTreasury />
    </>
  );
}
