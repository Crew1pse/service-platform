package main

import (
	"context"
	"errors"
	"log"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type orgProblem struct {
	status  int
	message string
}

func (e orgProblem) Error() string { return e.message }
func orgBad(message string) error  { return orgProblem{400, message} }
func orgDenied() error             { return orgProblem{403, "Недостаточно прав"} }
func orgMissing() error {
	return orgProblem{404, "Организация или запись не найдена"}
}
func orgConflict(message string) error { return orgProblem{409, message} }
func orgReply(c *gin.Context, err error) {
	var p orgProblem
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &p):
		c.JSON(p.status, gin.H{"error": p.message})
	case errors.Is(err, pgx.ErrNoRows):
		c.JSON(404, gin.H{"error": "Запись не найдена"})
	case errors.As(err, &pg) && pg.Code == "23505":
		c.JSON(409, gin.H{"error": "Такая запись уже существует или нарушено ограничение состава"})
	default:
		log.Printf("organization request: %v", err)
		c.JSON(500, gin.H{"error": "Не удалось выполнить операцию"})
	}
}

type orgView struct {
	ID             int64  `json:"id"`
	Kind           string `json:"kind"`
	Name           string `json:"name"`
	Role           string `json:"role,omitempty"`
	Status         string `json:"status"`
	MemberCount    int64  `json:"member_count"`
	TeamCount      int64  `json:"team_count"`
	ProviderStatus string `json:"provider_status,omitempty"`
}
type orgMember struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Email       string `json:"email,omitempty"`
	Role        string `json:"role"`
	Skill       string `json:"skill"`
	AccountRole string `json:"account_role"`
}
type orgInvite struct {
	ID             int64  `json:"id"`
	OrganizationID int64  `json:"organization_id"`
	Name           string `json:"name"`
	Role           string `json:"role"`
	Email          string `json:"email,omitempty"`
}
type orgTeam struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	MemberCount int64  `json:"member_count"`
}

const orgPageSize = 30

type orgPage[T any] struct {
	Items []T   `json:"items"`
	Next  int64 `json:"next_after_id"`
}

func orgRows[T any](rows pgx.Rows, err error, scan func(pgx.Rows) (T, error), id func(T) int64) (orgPage[T], error) {
	out := orgPage[T]{Items: []T{}}
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		item, e := scan(rows)
		if e != nil {
			return out, e
		}
		out.Items = append(out.Items, item)
	}
	if e := rows.Err(); e != nil {
		return out, e
	}
	if len(out.Items) > orgPageSize {
		out.Items = out.Items[:orgPageSize]
		out.Next = id(out.Items[len(out.Items)-1])
	}
	return out, nil
}
func orgID(c *gin.Context, key string) (int64, error) {
	n, e := strconv.ParseInt(c.Param(key), 10, 64)
	if e != nil || n <= 0 {
		return 0, orgBad("Некорректный идентификатор")
	}
	return n, nil
}
func orgCursor(c *gin.Context) (int64, error) {
	raw := c.DefaultQuery("after_id", "0")
	n, e := strconv.ParseInt(raw, 10, 64)
	if e != nil || n < 0 {
		return 0, orgBad("Некорректная страница")
	}
	return n, nil
}
func orgName(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) < 1 || utf8.RuneCountInString(s) > 120 || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return "", orgBad("Название: от 1 до 120 символов")
	}
	return s, nil
}
func orgMemberRole(role, kind string) bool {
	if kind == "independent_team" {
		return role == "master"
	}
	switch role {
	case "manager", "dispatcher", "accountant", "master":
		return true
	}
	return false
}
func orgCanManage(role string) bool { return role == "owner" || role == "manager" }
func orgAudit(ctx context.Context, tx pgx.Tx, org, actor int64, action string, entity int64) error {
	_, e := tx.Exec(ctx, `INSERT INTO organization_audit(organization_id,actor_id,action,entity_id) VALUES($1,$2,$3,$4)`, org, actor, action, entity)
	return e
}
func orgLock(ctx context.Context, tx pgx.Tx, id int64, write bool) (orgView, error) {
	var o orgView
	lock := " FOR SHARE"
	if write {
		lock = " FOR UPDATE"
	}
	e := tx.QueryRow(ctx, `SELECT id,kind,name,status FROM organizations WHERE id=$1 AND status='active'`+lock, id).Scan(&o.ID, &o.Kind, &o.Name, &o.Status)
	return o, e
}
func orgAccess(ctx context.Context, tx pgx.Tx, id, actor int64, write bool) (orgView, error) {
	o, e := orgLock(ctx, tx, id, write)
	if e != nil {
		return o, e
	}
	e = tx.QueryRow(ctx, `SELECT role FROM organization_members WHERE organization_id=$1 AND account_id=$2 AND status='active'`, id, actor).Scan(&o.Role)
	return o, e
}

type orgHandler func(*gin.Context, context.Context, pgx.Tx, account) (int, any, error)

func orgEndpoint(db *pgxpool.Pool, fn orgHandler) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		tx, e := db.Begin(ctx)
		if e != nil {
			orgReply(c, e)
			return
		}
		defer tx.Rollback(ctx)
		status, body, e := fn(c, ctx, tx, current(c))
		if e == nil {
			e = tx.Commit(ctx)
		}
		if e != nil {
			orgReply(c, e)
			return
		}
		c.JSON(status, body)
	}
}

type orgScopedHandler func(*gin.Context, context.Context, pgx.Tx, account, orgView) (int, any, error)

func orgScoped(db *pgxpool.Pool, write bool, fn orgScopedHandler) gin.HandlerFunc {
	return orgEndpoint(db, func(c *gin.Context, ctx context.Context, tx pgx.Tx, a account) (int, any, error) {
		id, e := orgID(c, "orgId")
		if e != nil {
			return 0, nil, e
		}
		o, e := orgAccess(ctx, tx, id, a.ID, write)
		if e != nil {
			return 0, nil, e
		}
		return fn(c, ctx, tx, a, o)
	})
}
func orgOK(e error) (int, any, error)                { return 200, gin.H{"ok": true}, e }
func orgCreated(id int64, e error) (int, any, error) { return 201, gin.H{"id": id}, e }
