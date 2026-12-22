export type Ticket = {
  id: number;
  owner: string;
  order_id: number | null;
  kind: "support" | "dispute";
  subject: string;
  status: "open" | "closed";
  created_at: string;
  updated_at: string;
};
export type TicketMessage = {
  id: number;
  sender: string;
  role: string;
  body: string;
  created_at: string;
};
export type Conversation = { ticket: Ticket; messages: TicketMessage[] };
export type Notification = {
  id: number;
  kind: "order" | "ticket" | "payout" | "team" | "chat" | "organization" | "crew";
  entity_id: number;
  message: string;
  created_at: string;
  read_at: string | null;
};
export type Inbox = { unread: number; entries: Notification[] };
