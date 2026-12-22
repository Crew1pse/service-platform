import { skills, type Skill } from "./planning";

export type CrewStatus = "requested" | "offered" | "confirmed" | "in_progress" |
  "awaiting_confirmation" | "completed" | "cancelled";
export type CrewMember = {
  worker_id: number; name: string; position: number; required_skill: Skill;
  status: "pending" | "accepted" | "declined" | "arrived" | "done";
  released: boolean;
};
export type CrewRequest = {
  id: number; client_id: number; skill: Skill; description: string; address: string;
  latitude: number; longitude: number; window_start: string; window_end: string;
  duration_minutes: number; crew_size: number; provider_kind: "company" | "team";
  required_skills: Skill[]; auto_match: boolean; match_attempts: number;
  last_match_attempt: string | null; next_match_at: string; match_state: CrewMatchState;
  late_at: string | null;
  status: CrewStatus; attempt_id: number | null; attempt_status: string; resolution_note: string;
  provider_name: string; planned_start: string | null; expires_at: string | null;
  members: CrewMember[];
  price_minor: number | null; my_net_minor: number | null;
};
export const crewStatus: Record<CrewStatus, string> = {
  requested: "Ожидает подбора", offered: "Подтверждение состава", confirmed: "Состав согласован",
  in_progress: "В работе", awaiting_confirmation: "Ожидает клиента",
  completed: "Завершено", cancelled: "Отменено",
};
export const crewMemberStatus: Record<CrewMember["status"], string> = {
  pending: "Ожидает ответа", accepted: "Принял", declined: "Отказался",
  arrived: "Прибыл", done: "Завершил работу",
};
export type CrewPage = { items: CrewRequest[]; next_after_id: number };

export type CrewMatchState = "idle" | "searching" | "no_match" | "unavailable" | "stale" | "offered" | "window_closed";
export const crewMatchLabel: Record<CrewMatchState, string> = {
  idle: "Ожидает проверки", searching: "Поиск состава",
  no_match: "Пока нет подходящего состава", unavailable: "Сервис подбора временно недоступен",
  stale: "Доступность мастеров изменилась", offered: "Предложения отправлены",
  window_closed: "Срок заявки истёк",
};
export function crewSkillsLabel(positions: Skill[]): string {
  const counts = new Map<Skill, number>();
  for (const skill of positions) counts.set(skill, (counts.get(skill) ?? 0) + 1);
  return [...counts].map(([skill, count]) => `${skills[skill]}${count > 1 ? " ×" + count : ""}`).join(" · ");
}

export type CrewQuote = {
  revision: string; price_minor: number; commission_minor: number; organization_minor: number;
  net_minor: number; commission_bps: number; organization_bps: number;
  lines: { position: number; service_id: number; service_name: string; gross_minor: number;
    commission_minor: number; organization_minor: number; net_minor: number }[];
};
