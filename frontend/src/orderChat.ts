export interface ChatMessage {
  id: number;
  sender: string;
  mine: boolean;
  body: string;
  created_at: string;
}
export interface ChatPage {
  messages: ChatMessage[];
  has_more: boolean;
  writable: boolean;
}
export interface ChatDraft { request_key: string; body: string }

export function chatAvailable(status: string) {
  return ["accepted", "on_the_way", "arrived", "in_progress", "awaiting_confirmation", "completed", "cancelled"].includes(status);
}

export function mergeChatMessages(previous: ChatMessage[], incoming: ChatMessage[]) {
  const unique = new Map<number, ChatMessage>();
  for (const message of [...previous, ...incoming]) unique.set(message.id, message);
  return [...unique.values()].sort((a, b) => a.id - b.id);
}

export function chatPath(orderId: number, cursor?: { after: number } | { before: number }) {
  const base = "/orders/" + orderId + "/chat";
  return cursor ? base + "?" + new URLSearchParams(Object.entries(cursor).map(([k, v]) => [k, String(v)])) : base;
}
