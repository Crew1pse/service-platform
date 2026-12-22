package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Database triggers keep notifications atomic with the mutations that produce
// them. They also cover automatic dispatch, not just HTTP status updates.
func migrateSupport(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
CREATE TABLE IF NOT EXISTS support_tickets (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 owner_id bigint NOT NULL REFERENCES accounts(id),
 order_id bigint REFERENCES orders(id),
 kind text NOT NULL CHECK(kind IN ('support','dispute')),
 subject text NOT NULL CHECK(length(trim(subject)) BETWEEN 1 AND 160),
 status text NOT NULL DEFAULT 'open' CHECK(status IN ('open','closed')),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 closed_by bigint REFERENCES accounts(id),
 CHECK(kind<>'dispute' OR order_id IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS support_owner_idx ON support_tickets(owner_id,updated_at DESC);
CREATE TABLE IF NOT EXISTS support_messages (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 ticket_id bigint NOT NULL REFERENCES support_tickets(id),
 sender_id bigint NOT NULL REFERENCES accounts(id),
 body text NOT NULL CHECK(length(trim(body)) BETWEEN 1 AND 3000),
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS support_messages_ticket_idx ON support_messages(ticket_id,id);
CREATE TABLE IF NOT EXISTS notifications (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 account_id bigint NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 kind text NOT NULL,
 entity_id bigint NOT NULL,
 message text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 read_at timestamptz
);
CREATE INDEX IF NOT EXISTS notification_account_idx ON notifications(account_id,id DESC);
CREATE INDEX IF NOT EXISTS notification_unread_idx ON notifications(account_id,id DESC) WHERE read_at IS NULL;

CREATE OR REPLACE FUNCTION notify_order_change() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE label text;
BEGIN
 IF TG_OP='UPDATE' AND NEW.status=OLD.status AND NEW.executor_id IS NOT DISTINCT FROM OLD.executor_id THEN RETURN NEW; END IF;
 label := CASE NEW.status
 WHEN 'created' THEN 'Создан или возвращён в очередь'
 WHEN 'offered' THEN 'Назначен исполнитель'
 WHEN 'accepted' THEN 'Исполнитель принял заказ'
 WHEN 'on_the_way' THEN 'Исполнитель выехал'
 WHEN 'arrived' THEN 'Исполнитель прибыл'
 WHEN 'in_progress' THEN 'Работа началась'
 WHEN 'awaiting_confirmation' THEN 'Работа ожидает подтверждения'
 WHEN 'completed' THEN 'Заказ завершён'
 WHEN 'cancelled' THEN 'Заказ отменён'
 ELSE NEW.status END;
 INSERT INTO notifications(account_id,kind,entity_id,message)
 SELECT id,'order',NEW.id,'Заказ #'||NEW.id||': '||label FROM accounts
 WHERE id=NEW.client_id OR id=NEW.executor_id;
 IF TG_OP='UPDATE' AND OLD.executor_id IS NOT NULL AND OLD.executor_id IS DISTINCT FROM NEW.executor_id THEN
  INSERT INTO notifications(account_id,kind,entity_id,message)
  VALUES(OLD.executor_id,'order',NEW.id,'Назначение заказа #'||NEW.id||' снято');
 END IF;
 IF NEW.status='created' THEN
  INSERT INTO notifications(account_id,kind,entity_id,message)
  SELECT id,'order',NEW.id,'Заказ #'||NEW.id||': требуется назначение' FROM accounts WHERE role='admin';
 END IF;
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS platform_order_notifications ON orders;
CREATE TRIGGER platform_order_notifications AFTER INSERT OR UPDATE OF status,executor_id ON orders FOR EACH ROW EXECUTE FUNCTION notify_order_change();

CREATE OR REPLACE FUNCTION notify_ticket_message() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE owner bigint;
BEGIN
 SELECT owner_id INTO owner FROM support_tickets WHERE id=NEW.ticket_id;
 IF owner=NEW.sender_id THEN
  INSERT INTO notifications(account_id,kind,entity_id,message)
  SELECT id,'ticket',NEW.ticket_id,'Новое сообщение в обращении #'||NEW.ticket_id FROM accounts WHERE role='admin';
 ELSE
  INSERT INTO notifications(account_id,kind,entity_id,message)
  VALUES(owner,'ticket',NEW.ticket_id,'Ответ поддержки в обращении #'||NEW.ticket_id);
 END IF;
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS platform_ticket_notifications ON support_messages;
CREATE TRIGGER platform_ticket_notifications AFTER INSERT ON support_messages FOR EACH ROW EXECUTE FUNCTION notify_ticket_message();

CREATE OR REPLACE FUNCTION notify_ticket_closed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.status='closed' AND OLD.status='open' THEN
  INSERT INTO notifications(account_id,kind,entity_id,message)
  VALUES(NEW.owner_id,'ticket',NEW.id,'Обращение #'||NEW.id||' закрыто');
 END IF;
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS platform_ticket_close_notifications ON support_tickets;
CREATE TRIGGER platform_ticket_close_notifications AFTER UPDATE OF status ON support_tickets FOR EACH ROW EXECUTE FUNCTION notify_ticket_closed();

CREATE OR REPLACE FUNCTION notify_payout_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP='INSERT' THEN
  INSERT INTO notifications(account_id,kind,entity_id,message)
  SELECT id,'payout',NEW.id,'Новая заявка на выплату #'||NEW.id FROM accounts WHERE role='admin';
 ELSIF NEW.status<>OLD.status THEN
  INSERT INTO notifications(account_id,kind,entity_id,message)
  VALUES(NEW.executor_id,'payout',NEW.id,'Выплата #'||NEW.id||': '|| CASE WHEN NEW.status='paid' THEN 'учтена как выплаченная' ELSE 'отклонена' END);
 END IF;
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS platform_payout_notifications ON payout_requests;
CREATE TRIGGER platform_payout_notifications AFTER INSERT OR UPDATE OF status ON payout_requests FOR EACH ROW EXECUTE FUNCTION notify_payout_change();
`)
	return err
}
