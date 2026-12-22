package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type crewQuoteInput struct {
	ServiceIDs []int64  `json:"service_ids"`
	Skills     []string `json:"required_skills"`
	Duration   int      `json:"duration_minutes"`
	Kind       string   `json:"provider_kind"`
}

type organizationRate struct {
	BasisPoints int   `json:"organization_bps"`
	Revision    int64 `json:"revision"`
}

type crewQuoteLine struct {
	Position     int    `json:"position"`
	ServiceID    int64  `json:"service_id"`
	Name         string `json:"service_name"`
	Skill        string `json:"skill"`
	Base         int64  `json:"base_minor"`
	Hourly       int64  `json:"hourly_minor"`
	TariffRev    int64  `json:"tariff_revision"`
	Gross        int64  `json:"gross_minor"`
	Commission   int64  `json:"commission_minor"`
	Organization int64  `json:"organization_minor"`
	Net          int64  `json:"net_minor"`
}

type crewQuote struct {
	Revision        string          `json:"revision"`
	Gross           int64           `json:"price_minor"`
	Commission      int64           `json:"commission_minor"`
	Organization    int64           `json:"organization_minor"`
	Net             int64           `json:"net_minor"`
	CommissionBPS   int             `json:"commission_bps"`
	OrganizationBPS int             `json:"organization_bps"`
	Lines           []crewQuoteLine `json:"lines"`
}

func validCrewQuoteInput(in crewQuoteInput) bool {
	if len(in.Skills) < 2 || len(in.Skills) > 4 || len(in.ServiceIDs) != len(in.Skills) ||
		in.Duration < 15 || in.Duration > 480 || (in.Kind != "team" && in.Kind != "company") {
		return false
	}
	for i, skill := range in.Skills {
		if !validSkill(skill) || in.ServiceIDs[i] < 1 {
			return false
		}
	}
	return true
}

// Rates apply to each position separately. The organization receives its
// share of the residual after platform commission; the worker gets the rest.
func calculateCrewQuote(in crewQuoteInput, services []catalogService, platform commissionSettings, organization organizationRate) (crewQuote, error) {
	if !validCrewQuoteInput(in) || len(services) != len(in.Skills) || organization.BasisPoints < 0 || organization.BasisPoints > 5000 {
		return crewQuote{}, orgBad("Проверьте услуги, позиции и длительность")
	}
	q := crewQuote{CommissionBPS: platform.BasisPoints, OrganizationBPS: organization.BasisPoints}
	for i, s := range services {
		if s.ID != in.ServiceIDs[i] || s.Skill != in.Skills[i] {
			return crewQuote{}, orgBad("Услуга не соответствует специальности позиции")
		}
		p, err := calculateQuote(s, platform, in.Duration)
		if err != nil {
			return crewQuote{}, orgBad(err.Error())
		}
		share := (p.Net*int64(organization.BasisPoints) + 5000) / 10000
		line := crewQuoteLine{i + 1, s.ID, s.Name, s.Skill, s.Base, s.Hourly, s.Revision, p.Price, p.Commission, share, p.Net - share}
		q.Lines = append(q.Lines, line)
		q.Gross += line.Gross
		q.Commission += line.Commission
		q.Organization += line.Organization
		q.Net += line.Net
	}
	// Include input and revisions, including the ordered skills and duration.
	// This is an optimistic concurrency token, not a financial authorization.
	raw, err := json.Marshal(struct {
		Input                                  crewQuoteInput
		Quote                                  crewQuote
		PlatformRevision, OrganizationRevision int64
	}{in, q, platform.Revision, organization.Revision})
	if err != nil {
		return crewQuote{}, err
	}
	sum := sha256.Sum256(raw)
	q.Revision = hex.EncodeToString(sum[:])
	return q, nil
}

func loadCrewQuote(ctx context.Context, tx pgx.Tx, in crewQuoteInput) (crewQuote, error) {
	if !validCrewQuoteInput(in) {
		return crewQuote{}, orgBad("Выберите услугу для каждой позиции")
	}
	// Keep the tariff and its revision stable through order insertion.
	services := make([]catalogService, len(in.ServiceIDs))
	for i, id := range in.ServiceIDs {
		s, err := scanService(tx.QueryRow(ctx, "SELECT "+serviceFields+" FROM catalog_services WHERE id=$1 AND active FOR SHARE", id))
		if errors.Is(err, pgx.ErrNoRows) {
			return crewQuote{}, orgConflict("Услуга недоступна. Обновите каталог")
		}
		if err != nil {
			return crewQuote{}, err
		}
		services[i] = s
	}
	var platform commissionSettings
	var organization organizationRate
	if err := tx.QueryRow(ctx, "SELECT commission_bps,revision FROM commerce_settings WHERE id=1 FOR SHARE").Scan(&platform.BasisPoints, &platform.Revision); err != nil {
		return crewQuote{}, err
	}
	if err := tx.QueryRow(ctx, "SELECT organization_bps,revision FROM crew_commerce_settings WHERE id=1 FOR SHARE").Scan(&organization.BasisPoints, &organization.Revision); err != nil {
		return crewQuote{}, err
	}
	return calculateCrewQuote(in, services, platform, organization)
}

func saveCrewQuote(ctx context.Context, tx pgx.Tx, id int64, q crewQuote) error {
	if _, err := tx.Exec(ctx, `INSERT INTO crew_quotes(request_id,revision,commission_bps,organization_bps,gross_minor) VALUES($1,$2,$3,$4,$5)`,
		id, q.Revision, q.CommissionBPS, q.OrganizationBPS, q.Gross); err != nil {
		return err
	}
	for _, l := range q.Lines {
		if _, err := tx.Exec(ctx, `INSERT INTO crew_quote_lines(request_id,position,service_id,service_name,skill,base_minor,hourly_minor,tariff_revision,gross_minor,commission_minor,organization_minor)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, id, l.Position, l.ServiceID, l.Name, l.Skill, l.Base, l.Hourly, l.TariffRev, l.Gross, l.Commission, l.Organization); err != nil {
			return err
		}
	}
	return nil
}

// Called inside the same locked transaction as client confirmation. Unpriced
// historical requests intentionally have no financial effect.
func settleCrew(ctx context.Context, tx pgx.Tx, r crewRequest, attempt int64) error {
	var priced bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM crew_quotes WHERE request_id=$1)", r.ID).Scan(&priced); err != nil || !priced {
		return err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO crew_settlements(request_id,attempt_id,provider_id,organization_id,provider_name)
 SELECT r.id,a.id,a.provider_id,p.organization_id,a.provider_name
 FROM crew_requests r JOIN crew_attempts a ON a.request_id=r.id
 JOIN providers p ON p.id=a.provider_id AND p.kind=r.provider_kind
 WHERE r.id=$1 AND a.id=$2 AND r.status='completed' AND a.status='completed'`, r.ID, attempt)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("group settlement missing completed attempt")
	}
	tag, err = tx.Exec(ctx, `INSERT INTO crew_settlement_members(request_id,position,executor_id,worker_name)
 SELECT l.request_id,l.position,m.worker_id,m.worker_name FROM crew_quote_lines l
 JOIN crew_slots m ON m.attempt_id=$2 AND m.position=l.position AND m.required_skill=l.skill
 WHERE l.request_id=$1 AND m.status='done'`, r.ID, attempt)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != int64(r.Size) {
		return fmt.Errorf("group settlement incomplete: %d of %d positions", tag.RowsAffected(), r.Size)
	}
	return nil
}

func crewCommerceRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.POST("/crew-requests/quote", orgEndpoint(db, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account) (int, any, error) {
		if a.Role != "client" {
			return 0, nil, orgDenied()
		}
		var in crewQuoteInput
		if c.ShouldBindJSON(&in) != nil {
			return 0, nil, orgBad("Некорректный расчёт")
		}
		q, err := loadCrewQuote(ctx, tx, in)
		return 200, q, err
	}))
	api.GET("/commerce/crew-rate", orgEndpoint(db, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account) (int, any, error) {
		if a.Role != "admin" {
			return 0, nil, orgDenied()
		}
		var rate organizationRate
		err := tx.QueryRow(ctx, "SELECT organization_bps,revision FROM crew_commerce_settings WHERE id=1").Scan(&rate.BasisPoints, &rate.Revision)
		return 200, rate, err
	}))
	api.PUT("/commerce/crew-rate", orgEndpoint(db, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account) (int, any, error) {
		if a.Role != "admin" {
			return 0, nil, orgDenied()
		}
		var rate organizationRate
		if c.ShouldBindJSON(&rate) != nil || rate.BasisPoints < 0 || rate.BasisPoints > 5000 || rate.Revision < 1 {
			return 0, nil, orgBad("Доля организации должна быть от 0 до 50%")
		}
		err := tx.QueryRow(ctx, `UPDATE crew_commerce_settings SET organization_bps=$1,revision=revision+1 WHERE id=1 AND revision=$2
 RETURNING organization_bps,revision`, rate.BasisPoints, rate.Revision).Scan(&rate.BasisPoints, &rate.Revision)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, orgConflict("Настройки изменились. Обновите страницу")
		}
		return 200, rate, err
	}))
}
