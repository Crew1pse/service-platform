import type { Order } from "./orders";

export const orderPages = ["orders", "available", "active", "history", "dispatch"];
export const pageSize = 20;
export interface OrderPage {
  items: Order[];
  total: number;
  limit: number;
  offset: number;
}
export interface OrderSearch {
  page: string;
  query: string;
  status: string;
  skill: string;
  offset: number;
  id?: number;
}
export function orderPageUrl(search: OrderSearch) {
  const scope = search.page === "available" ? "offered" :
    ["active", "history"].includes(search.page) ? search.page : "all";
  const params = new URLSearchParams({ scope, limit: String(pageSize), offset: String(search.offset) });
  if (search.id) params.set("id", String(search.id));
  if (search.query.trim()) params.set("q", search.query.trim());
  if (search.status) params.set("status", search.status);
  if (search.skill) params.set("skill", search.skill);
  return "/orders/page?" + params;
}

export interface OrderSummary { total: number; active: number; completed: number }
