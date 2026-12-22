import { isProviderPreference, type ProviderPreference } from "./providers";
export interface OrderDraft {
  request_key: string;
  service_id: number;
  description: string;
  competency: string;
  auto_match: boolean;
  provider_preference?: ProviderPreference;
  quote_revision: string;
  quote_price_minor: number;
  address: string;
  latitude: number | null;
  longitude: number | null;
  window_start: string;
  window_end: string;
  duration_minutes: number;
}

export function newRequestKey() {
  // Works on localhost and HTTPS; no dependence on Math.random.
  const bytes = new Uint8Array(16);
  crypto.getRandomValues(bytes);
  return Array.from(bytes, b => b.toString(16).padStart(2, "0")).join("");
}

export type Coordinate = number | string | null;
function coordinate(value: Coordinate, max: number): number | null | undefined {
  if (value === null || value === "") return null;
  if (typeof value !== "number" || !Number.isFinite(value) || Math.abs(value) > max) return undefined;
  return value;
}

export function validateAppointment(input: {
  address: string;
  latitude: Coordinate;
  longitude: Coordinate;
  autoMatch: boolean;
  windowStart: string;
  windowEnd: string;
  duration: number;
}, now = new Date()) {
  const fail = (error: string) => ({ ok: false as const, error });
  if (!input.address.trim() || Array.from(input.address.trim()).length > 500) return fail("Укажите адрес до 500 символов.");
  const latitude = coordinate(input.latitude, 90);
  const longitude = coordinate(input.longitude, 180);
  if (latitude === undefined || longitude === undefined || (latitude === null) !== (longitude === null))
    return fail("Введите корректную пару координат.");
  if (latitude === null)
    return fail("Для назначения мастера укажите координаты заказа.");
  if (!Number.isInteger(input.duration) || input.duration < 15 || input.duration > 480)
    return fail("Длительность работ — от 15 до 480 минут.");
  const start = new Date(input.windowStart), end = new Date(input.windowEnd);
  const interval = end.getTime() - start.getTime();
  const maxStart = new Date(now); maxStart.setDate(maxStart.getDate() + 90);
  if (!Number.isFinite(interval) || end <= now || start > maxStart ||
      interval < input.duration * 60000 || interval > 24 * 3600000)
    return fail("Выберите окно до 24 часов, в которое помещаются работы, не позднее 90 дней вперёд.");
  return { ok: true as const, latitude, longitude, start: start.toISOString(), end: end.toISOString() };
}

function storageKey(accountId: number) { return "platform:pending-order:" + accountId; }
export function rememberPendingOrder(accountId: number, draft: OrderDraft) {
  try { sessionStorage.setItem(storageKey(accountId), JSON.stringify(draft)); return true; }
  catch { return false; }
}
export function readPendingOrder(accountId: number): OrderDraft | null {
  try {
    const raw = sessionStorage.getItem(storageKey(accountId));
    if (!raw) return null;
    const value = JSON.parse(raw) as OrderDraft;
    if (!value || !/^[A-Za-z0-9_-]{16,80}$/.test(value.request_key) ||
        !Number.isSafeInteger(value.service_id) || value.service_id <= 0 ||
        typeof value.address !== "string" || typeof value.description !== "string" ||
        typeof value.competency !== "string" || typeof value.auto_match !== "boolean" ||
        (value.provider_preference !== undefined && !isProviderPreference(value.provider_preference)) ||
        typeof value.quote_revision !== "string" || !Number.isSafeInteger(value.quote_price_minor) ||
        !Number.isFinite(Date.parse(value.window_start)) || !Number.isFinite(Date.parse(value.window_end)) ||
        !Number.isInteger(value.duration_minutes)) return null;
    return value;
  } catch { return null; }
}
export function clearPendingOrder(accountId: number, expectedKey?: string) {
  try {
    if (expectedKey && readPendingOrder(accountId)?.request_key !== expectedKey) return;
    sessionStorage.removeItem(storageKey(accountId));
  } catch {}
}

// Pending requests contain an address and belong only to the same account.
// A different sign-in on this tab must not retain another account's draft.
export function clearOtherPendingOrders(accountId: number) {
  try {
    const prefix = "platform:pending-order:";
    const currentKey = storageKey(accountId);
    for (let i = sessionStorage.length - 1; i >= 0; i--) {
      const key = sessionStorage.key(i);
      if (key?.startsWith(prefix) && key !== currentKey) sessionStorage.removeItem(key);
    }
  } catch { /* Storage may be disabled by the browser. */ }
}
