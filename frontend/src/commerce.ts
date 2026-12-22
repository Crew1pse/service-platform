import type { Skill } from "./planning";
export type Service = {
  id: number;
  name: string;
  description: string;
  skill: Skill;
  base_minor: number;
  hourly_minor: number;
  active: boolean;
  revision: number;
};
export type Quote = {
  service_id: number;
  duration_minutes: number;
  price_minor: number;
  revision: string;
};
export type Commission = { commission_bps: number; revision: number };
export type Totals = {
  organization_minor: number;
  gross_minor: number;
  commission_minor: number;
  net_minor: number;
  requested_minor: number;
  paid_minor: number;
  available_minor: number;
};
export type Settlement = {
  source: "order" | "crew";
  position: number;
  organization_minor: number;
  order_id: number;
  executor_id: number;
  executor: string;
  title: string;
  gross_minor: number;
  commission_minor: number;
  net_minor: number;
  created_at: string;
};
export type Payout = {
  id: number;
  executor_id: number;
  executor: string;
  amount_minor: number;
  status: "requested" | "paid" | "rejected";
  created_at: string;
  resolved_at: string | null;
};
export type Finance = { totals: Totals; entries: Settlement[] };
const rubles = new Intl.NumberFormat("ru-RU", { style: "currency", currency: "RUB" });
export function money(value: number | null | undefined) {
  return value == null ? "Не оценён" : rubles.format(value / 100);
}
export function minorUnits(value: number) {
  return Math.round(value * 100);
}

export type PublicService = Pick<Service, "id" | "name" | "description" | "skill" | "base_minor" | "hourly_minor">;

export type OrganizationRate = { organization_bps: number; revision: number };
export type OrganizationFinance = {
  totals: Pick<Totals, "net_minor" | "requested_minor" | "paid_minor" | "available_minor">;
  entries: { request_id: number; organization_id: number; provider_name: string; gross_minor: number; net_minor: number; created_at: string }[];
  payouts: (Pick<Payout, "id" | "amount_minor" | "status" | "created_at" | "resolved_at"> & { organization_id: number; organization_name: string })[];
};
