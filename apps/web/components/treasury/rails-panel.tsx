import {
  ServiceMap,
  type ServiceMapNode,
} from "@/components/cortexcn/service-map";
import {
  BankIcon,
  EuroCircleIcon,
  FlashIcon,
  FlowConnectionIcon,
  MoneyExchange01Icon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon, type IconSvgElement } from "@hugeicons/react";

import { Button } from "@/components/ui/button";

import { DAILY, RAILS } from "./data";
import { total } from "./format";
import { Panel, PanelMenuButton } from "./panel";

const RAIL_ICONS: Record<string, IconSvgElement> = {
  ach: BankIcon,
  wire: FlashIcon,
  sepa: EuroCircleIcon,
};

/** Where each rail's card sits on the map, in percent: two up top, one below. */
const RAIL_POSITIONS: Record<string, { x: number; y: number }> = {
  ach: { x: 24, y: 51 },
  wire: { x: 76, y: 51 },
  sepa: { x: 50, y: 81 },
};

const icon = (svg: IconSvgElement) => <HugeiconsIcon icon={svg} />;

const NODES: ServiceMapNode[] = [
  {
    id: "hub",
    title: "Payment Hub",
    icon: icon(MoneyExchange01Icon),
    metrics: [
      {
        label: "ap/vendor-payouts",
        value: (total(DAILY.payments) / 1000).toFixed(2),
        unit: "k Payments",
      },
    ],
    x: 50,
    y: 20,
  },
  ...RAILS.map((rail) => ({
    id: rail.id,
    parent: "hub",
    title: rail.name,
    icon: icon(RAIL_ICONS[rail.id] ?? BankIcon),
    status: rail.status,
    statusLabel: rail.status === "healthy" ? "Healthy" : "Delayed",
    metrics: [
      { label: "Volume", value: rail.share, unit: "%" },
      { label: "Avg settle", value: rail.settleHours, unit: "h" },
    ],
    x: RAIL_POSITIONS[rail.id]?.x ?? 50,
    y: RAIL_POSITIONS[rail.id]?.y ?? 50,
  })),
];

/**
 * The payment hub and the rails it pays out on, with each rail's health. On
 * phones the map is taller, so its rows of cards stay apart, and it lays out
 * down to 360px before it scrolls sideways.
 */
export function RailsPanel() {
  return (
    <Panel
      actions={
        <>
          <Button
            className="@sm:inline-flex hidden @2xl:h-7 h-9"
            size="sm"
            type="button"
            variant="outline"
          >
            View Details
          </Button>
          <PanelMenuButton label="More options for payment rails" />
        </>
      }
      bare
      icon={FlowConnectionIcon}
      title="Payment Rails & Health"
    >
      <ServiceMap
        ariaLabel="Payment rails"
        caption="Last updated: Nov 2 / 10:03 AM"
        className="@xl:h-80 h-96"
        minWidth={360}
        nodes={NODES}
      />
    </Panel>
  );
}
