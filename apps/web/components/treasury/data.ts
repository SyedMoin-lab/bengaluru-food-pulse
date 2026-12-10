/**
 * Sample data for one week of vendor payouts at a finance team. Swap these
 * for your own queries; every part reads from here.
 */

/** One value per day for the last seven days, oldest first. */
export const DAILY = {
  payments: [148, 172, 163, 190, 181, 207, 223],
  settleHours: [20, 21, 22, 24, 22, 23, 22],
  /** Thousands of dollars paid out. */
  outflow: [298, 251, 276, 240, 262, 249, 264],
  holds: [4, 6, 5, 7, 4, 5, 7],
};

export type RailStatus = "healthy" | "warning";

export interface Rail {
  id: string;
  name: string;
  status: RailStatus;
  /** Share of this week's payments, in percent. */
  share: number;
  /** Average hours from release to settled. */
  settleHours: number;
}

export const RAILS: Rail[] = [
  { id: "ach", name: "ACH", status: "healthy", share: 68, settleHours: 26 },
  { id: "wire", name: "Wire", status: "healthy", share: 22, settleHours: 3 },
  { id: "sepa", name: "SEPA", status: "warning", share: 10, settleHours: 41 },
];

export type ExceptionAction = "held" | "escalated" | "retried";

export interface PaymentException {
  id: string;
  /** Minutes after midnight, for sorting. */
  minutes: number;
  payee: string;
  rule: string;
  memo: string;
  action: ExceptionAction;
}

export const EXCEPTIONS: PaymentException[] = [
  {
    id: "ex-1042",
    minutes: 10 * 60 + 42,
    payee: "payee_8921",
    rule: "Duplicate_Check_v2 (Same invoice)",
    memo: "INV-4532 from Alder Paper Co.",
    action: "held",
  },
  {
    id: "ex-1015",
    minutes: 10 * 60 + 15,
    payee: "payee_1104",
    rule: "Bank Detail Change (New account)",
    memo: "Please remit to the account ending 7731",
    action: "escalated",
  },
  {
    id: "ex-0930",
    minutes: 9 * 60 + 30,
    payee: "sys_scheduler",
    rule: "Rail Timeout (Wire > 30 min)",
    memo: "Batch WB-1182, 14 payments",
    action: "retried",
  },
  {
    id: "ex-0912",
    minutes: 9 * 60 + 12,
    payee: "payee_4480",
    rule: "Approval Limit (Over $50k a day)",
    memo: "Q4 retainer, Kestrel Freight",
    action: "escalated",
  },
  {
    id: "ex-0845",
    minutes: 8 * 60 + 45,
    payee: "payee_2210",
    rule: "Sanctions Screen (Name match 0.91)",
    memo: "Refund to Ostrava Trading s.r.o.",
    action: "held",
  },
  {
    id: "ex-0820",
    minutes: 8 * 60 + 20,
    payee: "payee_3307",
    rule: "Format Check (Missing PO number)",
    memo: "Invoice 88213, freight surcharge",
    action: "retried",
  },
];

export type RulePriority = "high" | "medium" | "low";

export interface RoutingRule {
  id: string;
  priority: RulePriority;
  field: string;
  operator: "==" | "<" | ">";
  values: string[];
  routeTo: string;
  cutoff: string;
  maxAmount: string;
}

export const ROUTING_RULES: RoutingRule[] = [
  {
    id: "01",
    priority: "high",
    field: "Priority",
    operator: "==",
    values: ["Urgent", "Payroll"],
    routeTo: "Wire",
    cutoff: "15:00 ET",
    maxAmount: "$250,000",
  },
  {
    id: "02",
    priority: "medium",
    field: "Currency",
    operator: "==",
    values: ["EUR"],
    routeTo: "SEPA",
    cutoff: "11:00 CET",
    maxAmount: "$100,000",
  },
  {
    id: "03",
    priority: "low",
    field: "Payee country",
    operator: "==",
    values: ["US"],
    routeTo: "ACH",
    cutoff: "17:30 ET",
    maxAmount: "$50,000",
  },
];
