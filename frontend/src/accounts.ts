export type Account = {
  id: number;
  name: string;
  role: "client" | "executor" | "admin";
  email: string;
  phone: string;
};

export type AccountSummary = Account & {
  email_verified: boolean;
  approved: boolean;
  created_at: string;
};

export const roleNames: Record<Account["role"], string> = {
  client: "Клиент",
  executor: "Исполнитель",
  admin: "Администратор",
};

export function accountLink() {
  const match = /^#(verify|reset)\?(.+)$/.exec(location.hash);
  if (!match) return null;
  const token = new URLSearchParams(match[2]).get("token") || "";
  return { mode: match[1] as "verify" | "reset", token };
}
