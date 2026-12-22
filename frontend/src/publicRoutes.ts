export type PublicRoute =
  | { kind: "home" | "catalog" | "masters" }
  | { kind: "service"; id: number }
  | { kind: "auth"; mode: "login" | "register"; role: "client" | "executor"; serviceId: number };

function positiveId(raw: string | null | undefined): number {
  const value = Number(raw);
  return Number.isSafeInteger(value) && value > 0 ? value : 0;
}

export function parsePublicRoute(hash: string): PublicRoute {
  const [path, query] = hash.replace(/^#/, "").split("?", 2);
  if (path === "catalog" || path === "masters") return { kind: path };
  const service = /^service\/(\d+)$/.exec(path);
  if (service && positiveId(service[1])) return { kind: "service", id: positiveId(service[1]) };
  if (path.startsWith("service/")) return { kind: "catalog" };
  if (["login", "register", "verify", "reset"].includes(path) || path.includes("/")) {
    const params = new URLSearchParams(query);
    return { kind: "auth", mode: path === "register" ? "register" : "login",
      role: params.get("role") === "executor" ? "executor" : "client", serviceId: positiveId(params.get("service")) };
  }
  return { kind: "home" };
}

export function authHash(mode: "login" | "register", role: "client" | "executor", serviceId?: number) {
  const params = new URLSearchParams();
  if (role === "executor") params.set("role", role);
  if (serviceId) params.set("service", String(serviceId));
  return "#" + mode + (params.size ? "?" + params.toString() : "");
}
