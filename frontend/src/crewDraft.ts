import { ref } from "vue";
import { ApiError, request } from "./api";
import { newRequestKey } from "./orderDraft";
import { skills, type Skill } from "./planning";

export type CrewCreation = {
  skill: Skill;
  required_skills: Skill[];
  service_ids: number[];
  duration_minutes: number;
  provider_kind: "company" | "team";
  quote_revision: string;
  quote_price_minor: number;
  auto_match: boolean;
  crew_size: number;
  description: string;
  address: string;
  latitude: number;
  longitude: number;
  window_start: string;
  window_end: string;
};

export type CrewDraft = CrewCreation & { request_key: string };
const prefix = "platform:pending-crew:";
function storageKey(accountId: number) { return prefix + accountId; }
function validSkill(value: unknown): value is Skill {
  return typeof value === "string" && Object.prototype.hasOwnProperty.call(skills, value);
}
function coordinate(value: unknown, limit: number): value is number {
  return typeof value === "number" && Number.isFinite(value) && Math.abs(value) <= limit;
}
function text(value: unknown, max: number): value is string {
  return typeof value === "string" && !!value.trim() && Array.from(value.trim()).length <= max;
}
export function readCrewDraft(accountId: number): CrewDraft | null {
  try {
    const raw = sessionStorage.getItem(storageKey(accountId));
    if (!raw) return null;
    const d = JSON.parse(raw) as CrewDraft;
    if (!d || typeof d.request_key !== "string" || !/^[A-Za-z0-9_-]{16,80}$/.test(d.request_key)
        || ![2,3,4].includes(d.crew_size) || !Array.isArray(d.required_skills)
        || d.required_skills.length !== d.crew_size || !d.required_skills.every(validSkill)
        || d.skill !== d.required_skills[0] || !Array.isArray(d.service_ids)
        || d.service_ids.length !== d.crew_size || !d.service_ids.every(n => Number.isSafeInteger(n) && n > 0)
        || !Number.isInteger(d.duration_minutes) || d.duration_minutes < 15 || d.duration_minutes > 480
        || !["company","team"].includes(d.provider_kind)
        || typeof d.quote_revision !== "string" || !/^[a-f0-9]{64}$/.test(d.quote_revision)
        || !Number.isSafeInteger(d.quote_price_minor) || d.quote_price_minor <= 0
        || typeof d.auto_match !== "boolean" || !text(d.address,500) || !text(d.description,1500)
        || !coordinate(d.latitude,90) || !coordinate(d.longitude,180)
        || typeof d.window_start !== "string" || typeof d.window_end !== "string"
        || !Number.isFinite(Date.parse(d.window_start)) || !Number.isFinite(Date.parse(d.window_end))) return null;
    // Do not revalidate the time against now. A committed request is still
    // recoverable after the appointment or quote has expired.
    return d;
  } catch { return null; }
}

export function clearPendingCrew(accountId: number, expectedKey?: string) {
  try {
    if (expectedKey && readCrewDraft(accountId)?.request_key !== expectedKey) return;
    sessionStorage.removeItem(storageKey(accountId));
  } catch {}
}

export function clearOtherPendingCrews(accountId: number) {
  try {
    for (let i=sessionStorage.length-1; i>=0; i--) {
      const key = sessionStorage.key(i);
      if (key?.startsWith(prefix) && key !== storageKey(accountId)) sessionStorage.removeItem(key);
    }
  } catch {}
}

export function useCrewCreation(accountId: number) {
  const pending = ref<CrewDraft | null>(readCrewDraft(accountId));
  async function submit(input?: CrewCreation): Promise<number> {
    if (!pending.value) {
      if (!input) throw new Error("Нет подготовленной заявки.");
      const draft: CrewDraft = {
        ...input, request_key: newRequestKey(),
        required_skills: [...input.required_skills], service_ids: [...input.service_ids],
      };
      try {
        sessionStorage.setItem(storageKey(accountId), JSON.stringify(draft));
      } catch {
        throw new Error("Не удалось сохранить ключ запроса. Заявка не отправлена. Разрешите хранилище вкладки.");
      }
      pending.value = draft;
    }
    const original = pending.value;
    try {
      const result = await request<{id: number}>("/crew-requests", "POST", original);
      if (!Number.isSafeInteger(result?.id) || result.id <= 0) throw new Error("Сервер не подтвердил номер заявки.");
      clearPendingCrew(accountId, original.request_key);
      pending.value = null;
      return result.id;
    } catch (e) {
      if (e instanceof ApiError && [400,403,409,422].includes(e.status) && e.code !== "request_key_conflict") {
        clearPendingCrew(accountId, original.request_key);
        pending.value = null;
      }
      throw e;
    }
  }
  return {pending, submit};
}
