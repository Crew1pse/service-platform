package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type crewRequest struct {
	ID               int64      `json:"id"`
	ClientID         int64      `json:"client_id"`
	Skill            string     `json:"skill"`
	Description      string     `json:"description"`
	Address          string     `json:"address"`
	Latitude         float64    `json:"latitude"`
	Longitude        float64    `json:"longitude"`
	WindowStart      time.Time  `json:"window_start"`
	WindowEnd        time.Time  `json:"window_end"`
	Duration         int        `json:"duration_minutes"`
	Size             int        `json:"crew_size"`
	ProviderKind     string     `json:"provider_kind"`
	Status           string     `json:"status"`
	RequiredSkills   []string   `json:"required_skills"`
	AutoMatch        bool       `json:"auto_match"`
	MatchAttempts    int        `json:"match_attempts"`
	LastMatchAttempt *time.Time `json:"last_match_attempt"`
	NextMatchAt      time.Time  `json:"next_match_at"`
	MatchState       string     `json:"match_state"`
}

const crewProjection = `r.id,r.client_id,r.skill,r.description,r.address,ST_Y(r.location::geometry),
 ST_X(r.location::geometry),r.window_start,r.window_end,r.duration_minutes,r.crew_size,r.provider_kind,r.status,r.required_skills,r.auto_match,r.match_attempts,r.last_match_attempt,r.next_match_at,r.match_state`

func scanCrew(row scanner, extra ...any) (crewRequest, error) {
	var r crewRequest
	args := []any{&r.ID, &r.ClientID, &r.Skill, &r.Description, &r.Address, &r.Latitude, &r.Longitude, &r.WindowStart, &r.WindowEnd, &r.Duration, &r.Size, &r.ProviderKind, &r.Status, &r.RequiredSkills, &r.AutoMatch, &r.MatchAttempts, &r.LastMatchAttempt, &r.NextMatchAt, &r.MatchState}
	err := row.Scan(append(args, extra...)...)
	return r, err
}

type crewView struct {
	crewRequest
	AttemptID      *int64          `json:"attempt_id"`
	ProviderName   string          `json:"provider_name"`
	PlannedStart   *time.Time      `json:"planned_start"`
	ExpiresAt      *time.Time      `json:"expires_at"`
	AttemptStatus  string          `json:"attempt_status"`
	ResolutionNote string          `json:"resolution_note"`
	Members        json.RawMessage `json:"members"`
	LateAt         *time.Time      `json:"late_at"`
	Price          *int64          `json:"price_minor"`
	MyNet          *int64          `json:"my_net_minor"`
}

func crewList(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		a := current(c)
		cursor, err := orgCursor(c)
		if err != nil {
			orgReply(c, err)
			return
		}
		rows, err := db.Query(c.Request.Context(), `SELECT `+crewProjection+`,
 ca.id,COALESCE(ca.provider_name,''),ca.planned_start,ca.expires_at,COALESCE(ca.status,''),COALESCE(ca.resolution_note,''),
 COALESCE((SELECT jsonb_agg(jsonb_build_object('worker_id',cs.worker_id,'name',cs.worker_name,'position',cs.position,
 'status',cs.status,'required_skill',cs.required_skill,'released',cs.released_at IS NOT NULL) ORDER BY cs.position)
 FROM crew_slots cs WHERE cs.attempt_id=ca.id),'[]'::jsonb),ca.late_at,q.gross_minor,
 CASE WHEN $1='executor' AND ca.status NOT IN ('released','cancelled') THEN (SELECT l.net_minor FROM crew_quote_lines l JOIN crew_slots own ON own.position=l.position AND own.attempt_id=ca.id WHERE l.request_id=r.id AND own.worker_id=$2) END
 FROM crew_requests r
 LEFT JOIN crew_quotes q ON q.request_id=r.id
 LEFT JOIN LATERAL (SELECT * FROM crew_attempts WHERE request_id=r.id ORDER BY id DESC LIMIT 1) ca ON true
 WHERE ($1='admin' OR ($1='client' AND r.client_id=$2) OR ($1='executor' AND ca.status<>'released' AND EXISTS(
 SELECT 1 FROM crew_slots cs WHERE cs.attempt_id=ca.id AND cs.worker_id=$2)))
 AND ($1<>'executor' OR r.id IN (SELECT hist.request_id FROM crew_slots own JOIN crew_attempts hist ON hist.id=own.attempt_id WHERE own.worker_id=$2))
 AND ($3::bigint=0 OR r.id<$3) ORDER BY r.id DESC LIMIT 31`, a.Role, a.ID, cursor)
		result, err := orgRows(rows, err, func(row pgx.Rows) (crewView, error) {
			var v crewView
			v.crewRequest, err = scanCrew(row, &v.AttemptID, &v.ProviderName, &v.PlannedStart, &v.ExpiresAt, &v.AttemptStatus, &v.ResolutionNote, &v.Members, &v.LateAt, &v.Price, &v.MyNet)
			return v, err
		}, func(v crewView) int64 { return v.ID })
		if err != nil {
			orgReply(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func validPositionRequirements(r crewRequest) bool {
	if len(r.RequiredSkills) != r.Size || r.Size < 2 || r.Size > 4 || r.Skill != r.RequiredSkills[0] {
		return false
	}
	for _, skill := range r.RequiredSkills {
		if !validSkill(skill) {
			return false
		}
	}
	return true
}

func validCrewRequest(r crewRequest, now time.Time) bool {
	return validPositionRequirements(r) && validSkill(r.Skill) && utf8.RuneCountInString(r.Description) >= 1 && utf8.RuneCountInString(r.Description) <= 1500 &&
		utf8.RuneCountInString(r.Address) >= 1 && utf8.RuneCountInString(r.Address) <= 500 &&
		(point{r.Latitude, r.Longitude}).valid() && r.Size >= 2 && r.Size <= 4 && r.Duration >= 15 && r.Duration <= 480 &&
		(r.ProviderKind == "team" || r.ProviderKind == "company") &&
		!r.WindowStart.Before(now.Add(-time.Minute)) && !r.WindowStart.After(now.AddDate(0, 0, 30)) &&
		!r.WindowEnd.Before(r.WindowStart.Add(time.Duration(r.Duration)*time.Minute)) &&
		!r.WindowEnd.After(r.WindowStart.Add(24*time.Hour))
}

func createCrew(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if current(c).Role != "client" {
			orgReply(c, orgDenied())
			return
		}
		var in createCrewRequest
		if c.ShouldBindJSON(&in) != nil || in.Latitude == nil || in.Longitude == nil {
			orgReply(c, orgBad("Заполните заявку и координаты"))
			return
		}
		if in.RequestKey != "" && !validRequestKey(in.RequestKey) {
			orgReply(c, orgBad("Некорректный ключ запроса"))
			return
		}
		in = normalizeCrewCreation(in)
		r := crewRequest{ClientID: current(c).ID, Skill: in.Skill, Description: in.Description, Address: in.Address,
			Latitude: *in.Latitude, Longitude: *in.Longitude, WindowStart: in.WindowStart, WindowEnd: in.WindowEnd, Duration: in.Duration, Size: in.Size, ProviderKind: in.ProviderKind, Status: "requested", RequiredSkills: in.RequiredSkills, AutoMatch: in.AutoMatch, MatchState: "idle"}
		ctx := c.Request.Context()
		tx, err := db.Begin(ctx)
		if err != nil {
			orgReply(c, err)
			return
		}
		defer tx.Rollback(ctx)
		if in.RequestKey != "" {
			existing, reserveErr := reserveCrewCreation(ctx, tx, r.ClientID, in)
			if errors.Is(reserveErr, errKeyConflict) {
				c.JSON(409, gin.H{"error": "Ключ запроса уже связан с другой заявкой", "code": "request_key_conflict"})
				return
			}
			if reserveErr != nil {
				orgReply(c, reserveErr)
				return
			}
			if existing != nil {
				previous, lookupErr := scanCrew(tx.QueryRow(ctx, "SELECT "+crewProjection+" FROM crew_requests r WHERE r.client_id=$1 AND r.id=$2", r.ClientID, *existing))
				if lookupErr != nil {
					orgReply(c, lookupErr)
					return
				}
				if err = tx.Commit(ctx); err != nil {
					orgReply(c, err)
					return
				}
				c.Header("Idempotent-Replay", "true")
				c.JSON(201, previous)
				return
			}
		}
		if !validCrewRequest(r, time.Now()) {
			orgReply(c, orgBad("Проверьте состав, адрес, координаты и интервал (до 24 часов, на ближайшие 30 дней)"))
			return
		}
		priced := in.ServiceIDs != nil || in.QuoteRevision != "" || in.QuotePrice != nil
		var quote crewQuote
		if priced {
			if len(in.QuoteRevision) != 64 || in.QuotePrice == nil || *in.QuotePrice < 1 {
				orgReply(c, orgBad("Сначала рассчитайте и подтвердите стоимость"))
				return
			}
			quote, err = loadCrewQuote(ctx, tx, crewQuoteInput{in.ServiceIDs, r.RequiredSkills, r.Duration, r.ProviderKind})
			if err != nil {
				orgReply(c, err)
				return
			}
			if quote.Revision != in.QuoteRevision || quote.Gross != *in.QuotePrice {
				orgReply(c, orgConflict("Тариф или комиссия изменились. Рассчитайте стоимость снова"))
				return
			}
		}
		err = tx.QueryRow(ctx, `INSERT INTO crew_requests(client_id,skill,description,address,location,window_start,window_end,duration_minutes,crew_size,provider_kind,required_skills,auto_match)
 VALUES($1,$2,$3,$4,ST_SetSRID(ST_MakePoint($5,$6),4326)::geography,$7,$8,$9,$10,$11,$12,$13) RETURNING id,next_match_at`,
			r.ClientID, r.Skill, r.Description, r.Address, r.Longitude, r.Latitude, r.WindowStart, r.WindowEnd, r.Duration, r.Size, r.ProviderKind, r.RequiredSkills, r.AutoMatch).Scan(&r.ID, &r.NextMatchAt)
		if err != nil {
			orgReply(c, err)
			return
		}
		if priced {
			if err = saveCrewQuote(ctx, tx, r.ID, quote); err != nil {
				orgReply(c, err)
				return
			}
		}
		if in.RequestKey != "" {
			tag, updateErr := tx.Exec(ctx, "UPDATE crew_creation_requests SET request_id=$3 WHERE client_id=$1 AND request_key=$2 AND request_id IS NULL", r.ClientID, in.RequestKey, r.ID)
			if updateErr != nil {
				orgReply(c, updateErr)
				return
			}
			if tag.RowsAffected() != 1 {
				orgReply(c, errors.New("crew creation key missing"))
				return
			}
		}
		if err = tx.Commit(ctx); err != nil {
			orgReply(c, err)
			return
		}
		c.JSON(201, r)
	}
}

func crewNotify(ctx context.Context, tx pgx.Tx, id, attempt int64, message string) error {
	_, err := tx.Exec(ctx, `INSERT INTO notifications(account_id,kind,entity_id,message)
 SELECT client_id,'crew',id,$3 FROM crew_requests WHERE id=$1
 UNION ALL SELECT worker_id,'crew',$1,$3 FROM crew_slots WHERE attempt_id=$2`, id, attempt, message)
	return err
}

func assignCrew(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if current(c).Role != "admin" {
			orgReply(c, orgDenied())
			return
		}
		id, err := orgID(c, "id")
		if err != nil {
			orgReply(c, err)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
		defer cancel()
		r, err := scanCrew(db.QueryRow(ctx, `SELECT `+crewProjection+` FROM crew_requests r WHERE r.id=$1`, id))
		if err != nil {
			orgReply(c, err)
			return
		}
		if r.Status != "requested" {
			orgReply(c, orgConflict("Заявка уже обработана"))
			return
		}
		candidates, err := crewCandidates(ctx, db, r, time.Now(), 0, []int64{})
		if err != nil {
			orgReply(c, err)
			return
		}
		plan, err := askCrewPlanner(ctx, r.RequiredSkills, candidates)
		if err != nil {
			orgReply(c, orgProblem{503, "Сервис подбора временно недоступен"})
			return
		}
		if plan == nil {
			orgReply(c, orgConflict("Нет свободного состава одного поставщика с общим интервалом"))
			return
		}
		err = commitCrewPlan(ctx, db, r, *plan, 0)
		if err != nil {
			orgReply(c, err)
			return
		}
		c.JSON(200, gin.H{"status": "offered"})
	}
}

func commitCrewPlan(ctx context.Context, db *pgxpool.Pool, r crewRequest, p crewPlan, autoAttempt int) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, assignmentLock); err != nil {
		return err
	}
	r, err = scanCrew(tx.QueryRow(ctx, `SELECT `+crewProjection+` FROM crew_requests r WHERE r.id=$1 FOR UPDATE`, r.ID))
	if err != nil {
		return err
	}
	if r.Status != "requested" || (autoAttempt > 0 && (!r.AutoMatch || r.MatchAttempts != autoAttempt || r.MatchState != "searching")) {
		return orgConflict("Заявка уже обработана или автоматический подбор остановлен")
	}
	if len(p.WorkerIDs) != r.Size || !validPositionRequirements(r) {
		return orgConflict("Состав изменился")
	}
	var provider providerChoice
	for _, worker := range p.WorkerIDs {
		provider, err = lockProvider(ctx, tx, p.ProviderID, worker, r.ProviderKind, false)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return orgConflict("Состав изменился. Повторите подбор")
			}
			return err
		}
	}
	now := time.Now()
	fresh, err := crewCandidates(ctx, tx, r, now, p.ProviderID, p.WorkerIDs)
	if err != nil {
		return err
	}
	if len(fresh) != r.Size {
		return orgConflict("Состав изменился. Повторите подбор")
	}
	start, fits := commonCrewStart(fresh, p.Start)
	if !fits {
		return orgConflict("Общий интервал больше недоступен")
	}
	byID := map[int64]crewCandidate{}
	for _, v := range fresh {
		byID[v.WorkerID] = v
	}
	var attempt int64
	if err = tx.QueryRow(ctx, `INSERT INTO crew_attempts(request_id,provider_id,provider_name,planned_start,expires_at,status)
 VALUES($1,$2,$3,$4,$5,'offered') RETURNING id`, r.ID, provider.ID, provider.Name, time.Unix(start, 0), now.Add(offerTimeout())).Scan(&attempt); err != nil {
		return err
	}
	for i, worker := range p.WorkerIDs {
		v, ok := byID[worker]
		if !ok || !slices.Contains(v.Skills, r.RequiredSkills[i]) {
			return orgConflict("Состав или квалификация изменились")
		}
		if _, err = tx.Exec(ctx, `INSERT INTO crew_slots(attempt_id,worker_id,worker_name,position,required_skill) VALUES($1,$2,$3,$4,$5)`, attempt, worker, v.Name, i+1, r.RequiredSkills[i]); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE crew_requests SET status='offered',match_state='offered' WHERE id=$1`, r.ID); err != nil {
		return err
	}
	if err = crewNotify(ctx, tx, r.ID, attempt, "Подобран состав бригады. Ожидается подтверждение всех мастеров"); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func crewRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	crewCommerceRoutes(api, db)
	api.GET("/crew-requests", crewList(db))
	api.POST("/crew-requests", createCrew(db))
	api.POST("/crew-requests/:id/assign", assignCrew(db))
	api.PUT("/crew-requests/:id/automatic", toggleCrewAutomatic(db))
	api.POST("/crew-requests/:id/action", crewAction(db))
}
