import { orderPages } from "./orderSearch";

export interface WorkspaceRoute {
  page: string;
  orderId?: number;
  serviceId?: number;
  chat: boolean;
}

export function parseWorkspaceRoute(hash: string, role: string, pages: readonly string[]): WorkspaceRoute | undefined {
  const [path, query] = hash.replace(/^#/, "").split("?", 2);
  const [encodedRole, page, rawId, ...rest] = path.split("/");
  try {
    if (decodeURIComponent(encodedRole) !== role || !pages.includes(page) || rest.length) return;
  } catch {
    return;
  }
  const id = rawId && /^[1-9]\d*$/.test(rawId) ? Number(rawId) : undefined;
  const validId = id !== undefined && Number.isSafeInteger(id) ? id : undefined;
  const orderId = orderPages.includes(page) ? validId : undefined;
  return { page, orderId, serviceId: page === "new" ? validId : undefined,
    chat: !!orderId && new URLSearchParams(query).get("chat") === "1" };
}

export function workspaceHash(role: string, page: string, id?: number, chat = false): string {
  const valid = id !== undefined && Number.isSafeInteger(id) && id > 0;
  const order = orderPages.includes(page);
  const suffix = valid && (order || page === "new") ? "/" + id : "";
  return "#" + encodeURIComponent(role) + "/" + page + suffix + (valid && order && chat ? "?chat=1" : "");
}
