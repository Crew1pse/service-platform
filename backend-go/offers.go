package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func offerTimeout() time.Duration {
	if n, err := strconv.Atoi(os.Getenv("OFFER_TIMEOUT_SECONDS")); err == nil && n >= 5 && n <= 900 {
		return time.Duration(n) * time.Second
	}
	return 2 * time.Minute
}
func previouslyRejected(ctx context.Context, tx pgx.Tx, order, worker int64) (bool, error) {
	var rejected bool
	err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM dispatch_offers WHERE order_id=$1 AND executor_id=$2 AND status IN ('declined','expired','cancelled'))", order, worker).Scan(&rejected)
	return rejected, err
}

// Caller owns the dispatch gate and the order row. Persist the feature snapshot
// in the same commit as the reservation and its order event.
func recordOffer(ctx context.Context, tx pgx.Tx, a assignment, o dispatchOrder, w dispatchWorker, source string) error {
	now := time.Now().UTC()
	provider, err := lockProvider(ctx, tx, a.ID, w.ID, o.ProviderPreference, false)
	if err != nil {
		return errors.New("Поставщик или согласие мастера изменились")
	}
	a.providerChoice = provider
	items, err := reservations(ctx, tx, w.ID)
	if err != nil {
		return err
	}
	start := a.PlannedStart
	slot, fits := slotAt(feasibleOrdinary(ctx, now, o, w, items, 0), start)
	if !fits || a.Duration != o.Duration {
		return errors.New("Запланированное время больше недоступно")
	}
	a.ETA = slot.ETA
	rejected, err := previouslyRejected(ctx, tx, o.ID, w.ID)
	if err != nil {
		return err
	}
	if rejected {
		return errors.New("Исполнитель уже отклонил или пропустил этот заказ")
	}
	now = time.Now().UTC()
	deadline := now.Add(offerTimeout())
	if last := start.Add(-time.Duration(a.ETA+routeBuffer) * time.Minute); last.Before(deadline) {
		deadline = last
	}
	if !deadline.After(now) {
		return errors.New("Недостаточно времени для ответа")
	}
	if a.Features == nil {
		features := featureSnapshot(o, w, a.ETA).withReservedMinutes(reservedMinutes(items))
		a.Features = &features
	}
	raw, err := json.Marshal(a.Features)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE orders SET status='offered',executor_id=$1,executor=$2,planned_start=$4,offer_expires_at=$5,provider_id=$6,provider_kind=$7,provider_name=$8 WHERE id=$3 AND status='created'`, w.ID, w.Name, o.ID, start, deadline, a.ID, a.Kind, a.Name)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("Заявка уже изменена")
	}
	if _, err = tx.Exec(ctx, `INSERT INTO dispatch_offers(order_id,executor_id,source,expires_at,planned_start,features,score,policy_version,provider_id,provider_kind,provider_name)
 VALUES($1,$2,$3,$4,$5,$6::jsonb,$7,$8,$9,$10,$11)`, o.ID, w.ID, source, deadline, start, string(raw), a.Score, a.Policy, a.ID, a.Kind, a.Name); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "INSERT INTO order_events(order_id,status,executor) VALUES($1,'offered',$2)", o.ID, w.Name)
	return err
}
func manualOffer(ctx context.Context, tx pgx.Tx, orderID, workerID int64) error {
	now := time.Now().UTC()
	o, err := scanDispatchOrder(tx.QueryRow(ctx, orderSelect+" AND id=$1 FOR UPDATE", orderID))
	if err != nil {
		return errors.New("Заявка недоступна")
	}
	w, err := scanDispatchWorker(tx.QueryRow(ctx, workerSelect+" AND a.id=$2 ORDER BY s.ends_at DESC LIMIT 1", now, workerID))
	if err != nil {
		return errors.New("Исполнитель занят, не на линии, вне смены или координаты устарели")
	}
	if !o.HasLocation {
		return errors.New("Нет координат заказа")
	}
	items, err := reservations(ctx, tx, w.ID)
	if err != nil {
		return err
	}
	slots := feasibleOrdinary(ctx, now, o, w, items, offerTimeout()+time.Minute)
	if len(slots) == 0 {
		return errors.New("Не подходит компетенция, маршрут или временное окно")
	}
	slot := slots[0]
	features := featureSnapshot(o, w, slot.ETA).withReservedMinutes(reservedMinutes(items))
	a := assignment{OrderID: o.ID, ExecutorID: w.ID, ExecutorName: w.Name, ETA: slot.ETA, PlannedStart: slot.Start, Duration: o.Duration, WorkerLocation: w.Location, OrderLocation: o.Location, Features: &features}
	provider, err := chooseProvider(ctx, tx, o, w.ID)
	if err != nil {
		return errors.New("У мастера нет активного поставщика нужного типа")
	}
	a.providerChoice = provider
	a.Policy = "manual"
	if err := recordOffer(ctx, tx, a, o, w, "manual"); err != nil {
		return errors.New("Не удалось назначить: исполнитель или заказ изменился, либо предложение уже было отклонено")
	}
	return nil
}
func applyAssignments(ctx context.Context, tx pgx.Tx, items []assignment, source, leaseToken string) error {
	sortAssignments(items)
	for _, a := range items {
		now := time.Now().UTC()
		o, err := scanDispatchOrder(tx.QueryRow(ctx, orderSelect+" AND id=$1 FOR UPDATE", a.OrderID))
		if err != nil {
			return err
		}
		w, err := scanDispatchWorker(tx.QueryRow(ctx, workerSelect+" AND a.id=$2 ORDER BY s.ends_at DESC LIMIT 1", now, a.ExecutorID))
		if err != nil || w.Location != a.WorkerLocation || o.Location != a.OrderLocation {
			return errors.New("Исполнитель недоступен или координаты изменились")
		}
		if source == "auto" {
			allowed, err := ownsDispatchClaim(ctx, tx, o.ID, leaseToken)
			if err != nil || !allowed {
				return errors.New("Автоподбор недоступен")
			}
		}
		if err = recordOffer(ctx, tx, a, o, w, source); err != nil {
			return err
		}
	}
	return nil
}

// A reservation is not a permanent guarantee: a worker can change availability
// or report a new location before accepting. Revalidate the live data, ignoring
// only the reservation belonging to this order.
func validateAcceptance(ctx context.Context, tx pgx.Tx, orderID, workerID int64) (time.Time, error) {
	now := time.Now().UTC()
	o, err := scanDispatchOrder(tx.QueryRow(ctx, strings.Replace(orderSelect, "status='created'", "status='offered'", 1)+" AND id=$1", orderID))
	if err != nil || !o.HasLocation {
		return time.Time{}, errors.New("Заказ недоступен")
	}
	w, err := scanDispatchWorker(tx.QueryRow(ctx, workerSelect+" AND a.id=$2 ORDER BY s.ends_at DESC LIMIT 1", now, workerID))
	if err != nil || !locationFresh(now, w.LocationUpdated) {
		return time.Time{}, errors.New("Проверьте статус, смену и координаты")
	}
	var providerID *int64
	if err = tx.QueryRow(ctx, `SELECT provider_id FROM orders WHERE id=$1`, orderID).Scan(&providerID); err != nil || providerID == nil {
		return time.Time{}, errors.New("Поставщик заказа не найден")
	}
	if _, err = lockProvider(ctx, tx, *providerID, workerID, o.ProviderPreference, true); err != nil {
		return time.Time{}, errors.New("Поставщик или состав изменились")
	}
	items, err := reservations(ctx, tx, workerID)
	if err != nil {
		return time.Time{}, err
	}
	remaining, item := withoutReservation(items, "order", orderID)
	if item != nil && item.Start != nil {
		if _, ok := slotAt(feasibleOrdinary(ctx, now, o, w, remaining, 0), *item.Start); ok {
			return *item.Start, nil
		}
	}

	return time.Time{}, errors.New("Временное окно или маршрут больше не подходят. Свяжитесь с диспетчером")

}

// The offer history is a state machine independent of the order status.
func updateOfferOutcome(ctx context.Context, tx pgx.Tx, orderID int64, old, next string, admin bool) error {
	var status string
	switch {
	case old == "offered" && next == "accepted":
		status = "accepted"
	case old == "offered" && next == "created":
		status = "declined"
		if admin {
			status = "cancelled"
		}
	case old == "offered" && next == "cancelled":
		status = "cancelled"
	case next == "cancelled":
		status = "cancelled"
	case next == "completed":
		status = "completed"
	}
	if old == "offered" {
		tag, err := tx.Exec(ctx, "UPDATE dispatch_offers SET status=$2,responded_at=clock_timestamp() WHERE order_id=$1 AND status='pending' AND ($2='cancelled' OR expires_at>clock_timestamp())", orderID, status)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errors.New("Срок предложения истёк")
		}
	} else if status != "" {
		// Existing V9 accepted orders have no offer history, so zero rows is valid.
		if _, err := tx.Exec(ctx, `UPDATE dispatch_offers SET status=$2,completed_at=CASE WHEN $2='completed' THEN clock_timestamp() ELSE completed_at END
 WHERE order_id=$1 AND status='accepted'`, orderID, status); err != nil {
			return err
		}
	} else if next == "arrived" {
		if _, err := tx.Exec(ctx, "UPDATE dispatch_offers SET arrival_at=clock_timestamp() WHERE order_id=$1 AND status='accepted'", orderID); err != nil {
			return err
		}
	}
	return nil
}

func expireOffers(ctx context.Context, db *pgxpool.Pool) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, assignmentLock); err != nil {
		return err
	}
	// Only pending offers expire. Once accepted, work is never reassigned by
	// the timer, even if the original response deadline passes.
	rows, err := tx.Query(ctx, `UPDATE dispatch_offers SET status='expired',responded_at=clock_timestamp()
 WHERE id IN (SELECT id FROM dispatch_offers WHERE status='pending' AND expires_at<=clock_timestamp() ORDER BY expires_at,id LIMIT 100) RETURNING order_id,executor_id`)
	if err != nil {
		return err
	}
	type expired struct{ order, worker int64 }
	items := []expired{}
	for rows.Next() {
		var item expired
		if err = rows.Scan(&item.order, &item.worker); err != nil {
			rows.Close()
			return err
		}
		items = append(items, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, item := range items {
		var name string
		err = tx.QueryRow(ctx, `UPDATE orders SET status='created',executor_id=NULL,executor='',planned_start=NULL,offer_expires_at=NULL,provider_id=NULL,provider_kind=NULL,provider_name=''
  WHERE id=$1 AND status='offered' AND executor_id=$2 RETURNING (SELECT name FROM accounts WHERE id=$2)`, item.order, item.worker).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "INSERT INTO order_events(order_id,status,executor) VALUES($1,'created',$2)", item.order, name); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func automaticDispatch(ctx context.Context, db *pgxpool.Pool, metrics *operationMetrics) {
	interval := 10 * time.Second
	if n, err := strconv.Atoi(os.Getenv("AUTO_MATCH_INTERVAL_SECONDS")); err == nil && n >= 1 && n <= 120 {
		interval = time.Duration(n) * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		tickCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		if err := expireOffers(tickCtx, db); err != nil {
			log.Printf("offer expiration: %v", err)
			cancel()
			continue
		}
		runDispatchBatch(tickCtx, db, metrics)
		cancel()
	}
}
