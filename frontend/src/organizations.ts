export type OrganizationKind = "company" | "independent_team";
export type OrganizationRole = "owner" | "manager" | "dispatcher" | "accountant" | "master";
export type TeamRole = "leader" | "member";
export type Page<T> = { items: T[]; next_after_id: number };
export type Organization = {
  id: number; kind: OrganizationKind; name: string; role?: OrganizationRole;
  status: "active" | "archived"; member_count: number; team_count: number;
  provider_status?: "pending" | "active" | "archived";
};
export type Member = {
  id: number; name: string; email?: string; role: OrganizationRole | TeamRole;
  skill: string; account_role: string;
};
export type Invitation = { id: number; organization_id: number; name: string; role: OrganizationRole; email?: string };
export type Team = { id: number; name: string; member_count: number };
export const organizationNames: Record<OrganizationKind, string> = { company: "Компания", independent_team: "Самостоятельная бригада" };
export const organizationRoles: Record<OrganizationRole | TeamRole, string> = {
  owner: "Владелец", manager: "Руководитель", dispatcher: "Диспетчер",
  accountant: "Бухгалтер", master: "Мастер", leader: "Бригадир", member: "Участник",
};
export const assignableRoles: OrganizationRole[] = ["master", "manager", "dispatcher", "accountant"];
export function emptyPage<T>(): Page<T> { return { items: [], next_after_id: 0 }; }
export function appendPage<T>(old: Page<T>, next: Page<T>): Page<T> {
  return { items: [...old.items, ...next.items], next_after_id: next.next_after_id };
}
