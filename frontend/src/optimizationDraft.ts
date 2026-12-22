import { newRequestKey } from "./orderDraft";

export const solveIdPattern = /^[a-f0-9]{8}-[a-f0-9]{4}-5[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/;
const prefix = "platform-solve-draft:";
const keyFor = (accountId: number) => prefix + accountId;
const maxAge = 45 * 60 * 1000; // shorter than the server's deduplication TTL

export type SolveDraft = {
  request_key: string;
  costs: number[][];
  created_at: number;
  job_id?: string;
};

function validMatrix(value: unknown): value is number[][] {
  if (!Array.isArray(value) || !value.length || value.length > 20 || !Array.isArray(value[0])) return false;
  const columns = value[0].length;
  return columns >= value.length && columns <= 20 && value.every(row =>
    Array.isArray(row) && row.length === columns &&
    row.every(cost => Number.isInteger(cost) && cost >= 0 && cost <= 100000));
}

export function newSolveDraft(costs: number[][]): SolveDraft {
  return { request_key: newRequestKey(), costs: costs.map(row => [...row]), created_at: Date.now() };
}

export function readSolveDraft(accountId: number): SolveDraft | null {
  try {
    const raw = sessionStorage.getItem(keyFor(accountId));
    if (!raw) return null;
    const value = JSON.parse(raw) as SolveDraft;
    const age = Date.now() - value?.created_at;
    if (!value || !/^[0-9a-f]{32}$/.test(value.request_key) ||
        !Number.isFinite(age) || age < -60000 || age > maxAge ||
        !validMatrix(value.costs) || (value.job_id !== undefined && !solveIdPattern.test(value.job_id))) {
      sessionStorage.removeItem(keyFor(accountId));
      return null;
    }
    return value;
  } catch { return null; }
}

export function saveSolveDraft(accountId: number, draft: SolveDraft): boolean {
  try { sessionStorage.setItem(keyFor(accountId), JSON.stringify(draft)); return true; }
  catch { return false; }
}

export function clearSolveDraft(accountId: number, expectedKey: string) {
  try {
    if (readSolveDraft(accountId)?.request_key === expectedKey)
      sessionStorage.removeItem(keyFor(accountId));
  } catch { /* The same key remains safe to replay within its lifetime. */ }
}

export function clearOtherSolveDrafts(accountId: number) {
  try {
    for (let i = sessionStorage.length - 1; i >= 0; i--) {
      const key = sessionStorage.key(i);
      if (key?.startsWith(prefix) && key !== keyFor(accountId)) sessionStorage.removeItem(key);
    }
  } catch { /* Storage is optional; do not block sign-in. */ }
}
