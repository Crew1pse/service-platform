export type ProviderKind = "solo" | "team" | "company";
export type ProviderPreference = ProviderKind | "any";
export const providerLabels: Record<ProviderPreference, string> = {
  solo: "Индивидуальный мастер",
  team: "Мастер от бригады",
  company: "Мастер от компании",
  any: "Любой подходящий поставщик",
};
export function isProviderPreference(value: unknown): value is ProviderPreference {
  return typeof value === "string" && Object.prototype.hasOwnProperty.call(providerLabels, value);
}
export type OrganizationProvider = {
  id: number;
  kind: "team" | "company";
  name: string;
  status: "pending" | "active";
  can_consent: boolean;
  consented: boolean;
  eligible_workers: number;
};
export type OrganizationJob = {
  id: number;
  title: string;
  status: string;
  provider_name: string;
  provider_kind: ProviderKind;
  executor: string;
  planned_start: string | null;
};
