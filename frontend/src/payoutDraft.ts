import { ref } from "vue";
import { ApiError, request } from "./api";
import { newRequestKey } from "./orderDraft";

export interface PayoutDraft {
  amount_minor: number;
  request_key: string;
}

export interface PayoutReceipt {
  id: number;
  amount_minor: number;
  status: "requested" | "paid" | "rejected";
}

const prefix = "platform:pending-payout:";

export function validPayoutAmount(amount: number) {
  return Number.isSafeInteger(amount) && amount >= 1 && amount <= 100_000_000_000;
}

export function payoutStorageKey(accountId: number, organizationId?: number) {
  return prefix + accountId + ":" + (organizationId === undefined ? "personal" : "org:" + organizationId);
}

export function readPayoutDraft(storageKey: string): PayoutDraft | null {
  try {
    const raw = sessionStorage.getItem(storageKey);
    if (!raw) return null;
    const value = JSON.parse(raw) as PayoutDraft;
    return value && validPayoutAmount(value.amount_minor) &&
      typeof value.request_key === "string" && /^[a-f0-9]{32}$/.test(value.request_key) ? value : null;
  } catch { return null; }
}

function payoutKeys(predicate: (key: string) => boolean): string[] {
  try {
    const keys: string[] = [];
    for (let i = 0; i < sessionStorage.length; i++) {
      const key = sessionStorage.key(i);
      if (key?.startsWith(prefix) && predicate(key)) keys.push(key);
    }
    return keys;
  } catch { return []; }
}

function removePayoutKeys(predicate: (key: string) => boolean) {
  for (const key of payoutKeys(predicate)) {
    try { sessionStorage.removeItem(key); } catch { /* Storage may be disabled. */ }
  }
}

export function hasPendingPayout(accountId: number) {
  return payoutKeys(key => key.startsWith(prefix + accountId + ":")).some(key => readPayoutDraft(key) !== null);
}
export function clearPendingPayouts(accountId: number) {
  removePayoutKeys(key => key.startsWith(prefix + accountId + ":"));
}
export function clearOtherPendingPayouts(accountId: number) {
  removePayoutKeys(key => !key.startsWith(prefix + accountId + ":"));
}

function confirmedReceipt(value: unknown, draft: PayoutDraft): value is PayoutReceipt {
  if (!value || typeof value !== "object") return false;
  const receipt = value as PayoutReceipt;
  return Number.isSafeInteger(receipt.id) && receipt.id > 0 &&
    receipt.amount_minor === draft.amount_minor &&
    ["requested", "paid", "rejected"].includes(receipt.status);
}

export function payoutReceiptMessage(receipt: PayoutReceipt) {
  if (receipt.status === "paid") return `Заявка №${receipt.id} уже учтена как выплаченная.`;
  if (receipt.status === "rejected") return `Заявка №${receipt.id} уже отклонена.`;
  return `Заявка №${receipt.id} принята на рассмотрение.`;
}

// Scope and endpoint are fixed together; a saved organization request cannot
// be sent to a different organization or the personal wallet.
export function usePayoutRequest(accountId?: number, organizationId?: number) {
  const valid = accountId !== undefined && Number.isSafeInteger(accountId) && accountId > 0 &&
    (organizationId === undefined || (Number.isSafeInteger(organizationId) && organizationId > 0));
  const storageKey = valid ? payoutStorageKey(accountId!, organizationId) : undefined;
  const endpoint = organizationId === undefined ? "/payouts" : `/organizations/${organizationId}/payouts`;
  const pending = ref<PayoutDraft | null>(storageKey ? readPayoutDraft(storageKey) : null);

  function clear(expected: PayoutDraft) {
    if (pending.value?.request_key !== expected.request_key) return;
    if (storageKey && readPayoutDraft(storageKey)?.request_key === expected.request_key) {
      try { sessionStorage.removeItem(storageKey); } catch { /* Replay remains safe. */ }
    }
    pending.value = null;
  }

  async function submit(amount?: number): Promise<PayoutReceipt> {
    if (!storageKey) throw new Error("Запрос выплаты недоступен.");
    if (!pending.value) {
      if (amount === undefined || !validPayoutAmount(amount)) throw new Error("Укажите корректную сумму.");
      const draft = { amount_minor: amount, request_key: newRequestKey() };
      try { sessionStorage.setItem(storageKey, JSON.stringify(draft)); }
      catch { throw new Error("Не удалось сохранить ключ запроса. Выплата не отправлена."); }
      pending.value = draft;
    }
    const draft = pending.value;
    try {
      const receipt = await request<unknown>(endpoint, "POST", draft);
      if (!confirmedReceipt(receipt, draft)) {
        throw new Error("Сервер не подтвердил номер, сумму или статус выплаты. Повторите исходный запрос.");
      }
      clear(draft);
      return receipt;
    } catch (e) {
      // Only a definitive rejection from the payout API frees the key.
      // Unknown conflicts and malformed success responses may mean that a
      // request already exists and must not be sent with a fresh key.
      if (e instanceof ApiError &&
          ((e.status === 400 && e.code === "invalid_payout") ||
           (e.status === 409 && e.code === "insufficient_funds"))) clear(draft);
      throw e;
    }
  }

  return { pending, submit };
}
