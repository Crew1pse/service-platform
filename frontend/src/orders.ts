import type { Skill } from "./planning";
import type { ProviderKind, ProviderPreference } from "./providers";

export interface Order {
  id: number;
  provider_preference?: ProviderPreference;
  provider_id?: number | null;
  provider_kind?: ProviderKind | null;
  provider_name?: string;
  title: string;
  address: string;
  status: string;
  executor: string;
  created_at: string;
  skill: Skill;
  window_start: string | null;
  window_end: string | null;
  duration_minutes: number;
  planned_start: string | null;
  price_minor: number | null;
  net_minor: number | null;
  review_rating: number | null;
  review_comment: string | null;
  description: string;
  competency: string;
  auto_match: boolean;
  offer_expires_at: string | null;
  offer_attempts: number;
  last_match_attempt: string | null;
  estimated_finish_at?: string | null;
}

export const orderLabels: Record<string, string> = {
  created: "Новая", offered: "Предложена", accepted: "Принята",
  on_the_way: "В пути", arrived: "Прибыл", in_progress: "В работе",
  awaiting_confirmation: "Ожидает подтверждения", completed: "Завершена", cancelled: "Отменена",
};

export const progress = ["created", "offered", "accepted", "on_the_way", "arrived", "in_progress", "awaiting_confirmation", "completed"];
export const activeStatuses = progress.slice(2, -1);

export function statusTone(status: string) {
  if (status === "cancelled") return "danger";
  if (status === "completed" || status === "in_progress") return "success";
  if (status === "created" || status === "offered" || status === "awaiting_confirmation") return "warning";
  return "neutral";
}


export function offerSeconds(deadline: string | null, now: number): number | null {
  if (!deadline) return null;
  const milliseconds = Date.parse(deadline) - now;
  return Number.isFinite(milliseconds) ? Math.max(0, Math.ceil(milliseconds / 1000)) : null;
}
