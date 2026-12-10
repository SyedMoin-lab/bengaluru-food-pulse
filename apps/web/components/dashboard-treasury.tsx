import {
  Clock01Icon,
  MoneySend01Icon,
  PauseIcon,
  Wallet01Icon,
} from "@hugeicons/core-free-icons";

import { DAILY } from "./treasury/data";
import { ExceptionsPanel } from "./treasury/exceptions-table";
import { average, total } from "./treasury/format";
import { KpiCard, type KpiCardProps } from "./treasury/kpi-card";
import { PolicyPanel } from "./treasury/policy-panel";
import { TreasuryRail } from "./treasury/rail";
import { RailsPanel } from "./treasury/rails-panel";
import { TreasuryTopBar } from "./treasury/top-bar";
import { TreasuryViewBar } from "./treasury/view-bar";

const KPIS: KpiCardProps[] = [
  {
    label: "Payments Sent",
    icon: MoneySend01Icon,
    value: (total(DAILY.payments) / 1000).toFixed(2),
    unit: "k",
    series: DAILY.payments,
    tone: "fill-blue-500",
    changeLabel: "Payments increased by",
    change: "+12%",
    direction: "up",
    good: true,
  },
  {
    label: "Avg. Settlement",
    icon: Clock01Icon,
    value: String(average(DAILY.settleHours)),
    unit: "h",
    series: DAILY.settleHours,
    tone: "fill-violet-500",
    changeLabel: "Settlement slowed by",
    change: "3h",
    direction: "up",
    good: false,
  },
  {
    label: "Total Outflow",
    icon: Wallet01Icon,
    prefix: "$",
    value: (total(DAILY.outflow) / 1000).toFixed(2),
    unit: "M",
    series: DAILY.outflow,
    tone: "fill-orange-500",
    changeLabel: "Outflow decreased by",
    change: "$120k",
    direction: "down",
    good: true,
  },
  {
    label: "Held Payments",
    icon: PauseIcon,
    value: String(total(DAILY.holds)),
    series: DAILY.holds,
    tone: "fill-red-500",
    changeLabel: "Holds increased by",
    change: "+3",
    direction: "up",
    good: false,
  },
];

/**
 * A finance team's vendor payout overview: four key numbers, the payment
 * rails and their health, today's payment exceptions, and the active payment
 * policy with its controls and routing rules.
 *
 * Each part lives in ./treasury, and the sample data in ./treasury/data.ts.
 *
 * The layout follows the dashboard's own width, not the window's, so it
 * also fits beside an app sidebar. Under 672px the rail turns into a menu in
 * the top bar; from 1152px the policy sits beside the rails and exceptions.
 */
export function DashboardTreasury() {
  return (
    <div className="@container flex w-full flex-col overflow-hidden rounded-xl border bg-background text-foreground">
      <TreasuryTopBar />

      <div className="flex min-w-0 flex-1">
        <TreasuryRail />

        <div className="flex min-w-0 flex-1 flex-col @xl:gap-3 gap-2 @xl:px-3 px-2 @xl:pb-3 pb-2 @2xl:pl-0">
          <h2 className="sr-only">Vendor payouts overview</h2>
          <TreasuryViewBar />

          <section
            aria-label="Key numbers"
            className="grid @6xl:grid-cols-4 @xl:grid-cols-2 grid-cols-1 @xl:gap-3 gap-2"
          >
            {KPIS.map((kpi) => (
              <KpiCard key={kpi.label} {...kpi} />
            ))}
          </section>

          <div className="grid @6xl:grid-cols-2 @xl:gap-3 gap-2">
            <div className="flex min-w-0 flex-col @xl:gap-3 gap-2">
              <RailsPanel />
              <ExceptionsPanel />
            </div>
            {/* Beside the left column, it takes that column's height and the
                policy scrolls. Stacked, it grows on phones and caps on tablets. */}
            <PolicyPanel className="@6xl:h-0 @6xl:max-h-none @xl:max-h-[44rem] @6xl:min-h-full" />
          </div>
        </div>
      </div>
    </div>
  );
}
