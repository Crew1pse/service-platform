package main

import (
	"context"
	"errors"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

var errInvalidToken = errors.New("invalid or expired token")

func auditAccount(ctx context.Context, tx pgx.Tx, id int64, actor *int64, action string) error {
	_, err := tx.Exec(ctx, "INSERT INTO account_audit(account_id,actor_id,action) VALUES($1,$2,$3)", id, actor, action)
	return err
}

// The caller holds the account row lock (or has just created the account).
func issueToken(ctx context.Context, tx pgx.Tx, id int64, purpose string) (string, error) {
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	if _, err = tx.Exec(ctx, "UPDATE account_tokens SET used_at=now() WHERE account_id=$1 AND purpose=$2 AND used_at IS NULL", id, purpose); err != nil {
		return "", err
	}
	minutes := 30
	if purpose == "verify" {
		minutes = 1440
	}
	_, err = tx.Exec(ctx, "INSERT INTO account_tokens(digest,account_id,purpose,expires_at) VALUES($1,$2,$3,now()+make_interval(mins=>$4))", digest(token), id, purpose, minutes)
	return token, err
}

// Acquire locks in account -> token order, matching token issuance and reset.
func consumeToken(ctx context.Context, tx pgx.Tx, token, purpose string) (int64, error) {
	if !validToken(token) {
		return 0, errInvalidToken
	}
	var id int64
	err := tx.QueryRow(ctx, "SELECT account_id FROM account_tokens WHERE digest=$1 AND purpose=$2", digest(token), purpose).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errInvalidToken
	}
	if err != nil {
		return 0, err
	}
	if err = tx.QueryRow(ctx, "SELECT id FROM accounts WHERE id=$1 FOR UPDATE", id).Scan(&id); err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, "UPDATE account_tokens SET used_at=clock_timestamp() WHERE account_id=$1 AND digest=$2 AND purpose=$3 AND used_at IS NULL AND expires_at>clock_timestamp()", id, digest(token), purpose)
	if err != nil {
		return 0, err
	}
	if tag.RowsAffected() != 1 {
		return 0, errInvalidToken
	}
	return id, nil
}

func mailToken(m tokenMailer, email, purpose, token string) {
	if token != "" && m.sendToken(email, purpose, token) != nil {
		log.Printf("Account mail delivery failed (purpose: %s)", purpose)
	}
}
func accepted(c *gin.Context) {
	c.JSON(202, gin.H{"ok": true, "message": "Если запрос применим к этому адресу, письмо будет отправлено."})
}
func badInput(c *gin.Context, msg string) { c.JSON(400, gin.H{"error": msg}) }
func tokenError(c *gin.Context, err error) {
	if errors.Is(err, errInvalidToken) {
		badInput(c, "Ссылка недействительна или срок её действия истёк")
		return
	}
	c.Status(500)
}

func registerAccount(db *pgxpool.Pool, m tokenMailer) gin.HandlerFunc {
	return func(c *gin.Context) {
		var in struct {
			Name     string `json:"name"`
			Email    string `json:"email"`
			Password string `json:"password"`
			Role     string `json:"role"`
		}
		if c.ShouldBindJSON(&in) != nil {
			badInput(c, "Некорректный запрос")
			return
		}
		email, ok := normalizedEmail(in.Email)
		name := strings.TrimSpace(in.Name)
		if !ok || strings.HasSuffix(email, "@demo.local") || !validName(name) || !validPassword(in.Password) || (in.Role != "client" && in.Role != "executor") {
			badInput(c, "Проверьте имя, почту, роль и пароль (12–72 байта)")
			return
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
		if err != nil {
			c.Status(500)
			return
		}
		ctx := c.Request.Context()
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		var id int64
		err = tx.QueryRow(ctx, "INSERT INTO accounts(email,name,role,password_hash,email_verified,approved) VALUES($1,$2,$3,$4,false,$5) ON CONFLICT(email) DO NOTHING RETURNING id", email, name, in.Role, string(hash), in.Role == "client").Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			accepted(c)
			return
		}
		if err != nil {
			c.Status(500)
			return
		}
		token, err := issueToken(ctx, tx, id, "verify")
		if err != nil || auditAccount(ctx, tx, id, &id, "registered") != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		mailToken(m, email, "verify", token)
		accepted(c)
	}
}
func requestToken(db *pgxpool.Pool, m tokenMailer, purpose string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var in struct {
			Email string `json:"email"`
		}
		if c.ShouldBindJSON(&in) != nil {
			badInput(c, "Некорректный запрос")
			return
		}
		email, ok := normalizedEmail(in.Email)
		if !ok {
			badInput(c, "Введите корректный email")
			return
		}
		ctx := c.Request.Context()
		allowed, err := mailTargetQuota(ctx, db, email, purpose)
		if err != nil {
			quotaUnavailable(c)
			return
		}
		if !allowed {
			// Same response for an unknown account or a suppressed repeat.
			// No token is superseded and no SMTP call is made.
			accepted(c)
			return
		}
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		var id int64
		var verified bool
		err = tx.QueryRow(ctx, "SELECT id,email_verified FROM accounts WHERE email=$1 FOR UPDATE", email).Scan(&id, &verified)
		if errors.Is(err, pgx.ErrNoRows) {
			accepted(c)
			return
		}
		if err != nil {
			c.Status(500)
			return
		}
		if (purpose == "verify" && verified) || (purpose == "reset" && !verified) {
			accepted(c)
			return
		}
		token, err := issueToken(ctx, tx, id, purpose)
		if err != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		mailToken(m, email, purpose, token)
		accepted(c)
	}
}
func verifyAccount(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		var in struct {
			Token string `json:"token"`
		}
		if c.ShouldBindJSON(&in) != nil {
			badInput(c, "Некорректный запрос")
			return
		}
		ctx := c.Request.Context()
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		id, err := consumeToken(ctx, tx, in.Token, "verify")
		if err != nil {
			tokenError(c, err)
			return
		}
		if _, err = tx.Exec(ctx, "UPDATE accounts SET email_verified=true WHERE id=$1", id); err != nil || auditAccount(ctx, tx, id, &id, "email_verified") != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"ok": true})
	}
}
func updatePassword(ctx context.Context, tx pgx.Tx, id int64, hash, action string) error {
	if _, err := tx.Exec(ctx, "UPDATE accounts SET password_hash=$2 WHERE id=$1", id, hash); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "DELETE FROM sessions WHERE account_id=$1", id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "UPDATE account_tokens SET used_at=now() WHERE account_id=$1 AND purpose='reset' AND used_at IS NULL", id); err != nil {
		return err
	}
	return auditAccount(ctx, tx, id, &id, action)
}
func resetPassword(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		var in struct {
			Token    string `json:"token"`
			Password string `json:"password"`
		}
		if c.ShouldBindJSON(&in) != nil || !validPassword(in.Password) || !validToken(in.Token) {
			badInput(c, "Проверьте ссылку и новый пароль")
			return
		}
		ctx := c.Request.Context()
		var active bool
		err := db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM account_tokens WHERE digest=$1 AND purpose='reset' AND used_at IS NULL AND expires_at>now())", digest(in.Token)).Scan(&active)
		if err != nil {
			c.Status(503)
			return
		}
		if !active {
			tokenError(c, errInvalidToken)
			return
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
		if err != nil {
			c.Status(500)
			return
		}
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		id, err := consumeToken(ctx, tx, in.Token, "reset")
		if err != nil {
			tokenError(c, err)
			return
		}
		if updatePassword(ctx, tx, id, string(hash), "password_reset") != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"ok": true})
	}
}
func updateProfile(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		var in struct {
			Name  string `json:"name"`
			Phone string `json:"phone"`
		}
		if c.ShouldBindJSON(&in) != nil {
			badInput(c, "Некорректный запрос")
			return
		}
		in.Name = strings.TrimSpace(in.Name)
		in.Phone = strings.TrimSpace(in.Phone)
		if !validName(in.Name) || !validPhone(in.Phone) {
			badInput(c, "Проверьте имя и телефон")
			return
		}
		a := current(c)
		ctx := c.Request.Context()
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		if err = tx.QueryRow(ctx, "UPDATE accounts SET name=$2,phone=$3 WHERE id=$1 RETURNING name,phone", a.ID, in.Name, in.Phone).Scan(&a.Name, &a.Phone); err != nil || auditAccount(ctx, tx, a.ID, &a.ID, "profile_updated") != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(200, a)
	}
}
func changePassword(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		var in struct {
			Old string `json:"old_password"`
			New string `json:"new_password"`
		}
		if c.ShouldBindJSON(&in) != nil || !validPassword(in.New) || len(in.Old) > 72 || in.New == in.Old {
			badInput(c, "Введите отличный от текущего новый пароль (12–72 байта)")
			return
		}
		ctx := c.Request.Context()
		id := current(c).ID
		var oldHash string
		err := db.QueryRow(ctx, "SELECT password_hash FROM accounts WHERE id=$1 AND approved AND email_verified", id).Scan(&oldHash)
		if errors.Is(err, pgx.ErrNoRows) {
			c.Status(401)
			return
		}
		if err != nil {
			c.Status(503)
			return
		}
		if bcrypt.CompareHashAndPassword([]byte(oldHash), []byte(in.Old)) != nil {
			badInput(c, "Текущий пароль неверен")
			return
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(in.New), bcrypt.DefaultCost)
		if err != nil {
			c.Status(500)
			return
		}
		// A concurrent reset/change or revocation must still beat this
		// request. Recheck the hash and session under the account lock.
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		var freshHash string
		err = tx.QueryRow(ctx, "SELECT password_hash FROM accounts WHERE id=$1 AND approved AND email_verified FOR UPDATE", id).Scan(&freshHash)
		if errors.Is(err, pgx.ErrNoRows) {
			c.Status(401)
			return
		}
		if err != nil {
			c.Status(503)
			return
		}
		if freshHash != oldHash {
			c.Status(401)
			return
		}
		token, _ := c.Cookie("session")
		active, err := lockedSessionValid(ctx, tx, id, token)
		if err != nil {
			c.Status(503)
			return
		}
		if !active {
			c.Status(401)
			return
		}
		if updatePassword(ctx, tx, id, string(hash), "password_changed") != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		setSession(c, "", -1)
		c.JSON(200, gin.H{"ok": true})
	}
}

type accountSummary struct {
	account
	Verified bool      `json:"email_verified"`
	Approved bool      `json:"approved"`
	Created  time.Time `json:"created_at"`
}

func listAccounts(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if current(c).Role != "admin" {
			c.Status(403)
			return
		}
		rows, err := db.Query(c.Request.Context(), "SELECT id,name,role,email,phone,email_verified,approved,created_at FROM accounts ORDER BY (role='executor' AND NOT approved AND email_verified) DESC,id DESC LIMIT 200")
		if err != nil {
			c.Status(500)
			return
		}
		defer rows.Close()
		out := []accountSummary{}
		for rows.Next() {
			var a accountSummary
			if rows.Scan(&a.ID, &a.Name, &a.Role, &a.Email, &a.Phone, &a.Verified, &a.Approved, &a.Created) != nil {
				c.Status(500)
				return
			}
			out = append(out, a)
		}
		if rows.Err() != nil {
			c.Status(500)
			return
		}
		c.JSON(200, out)
	}
}
func approveAccount(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor := current(c)
		if actor.Role != "admin" {
			c.Status(403)
			return
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id < 1 {
			badInput(c, "Некорректный идентификатор")
			return
		}
		ctx := c.Request.Context()
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		tag, err := tx.Exec(ctx, "UPDATE accounts SET approved=true WHERE id=$1 AND role='executor' AND email_verified AND NOT approved", id)
		if err != nil {
			c.Status(500)
			return
		}
		if tag.RowsAffected() != 1 {
			c.JSON(409, gin.H{"error": "Исполнитель уже одобрен, не найден или не подтвердил почту"})
			return
		}
		if auditAccount(ctx, tx, id, &actor.ID, "executor_approved") != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"ok": true})
	}
}
func accountRoutes(public, api *gin.RouterGroup, db *pgxpool.Pool, m tokenMailer) {
	limiter := authLimiter{db: db, scope: "account-forms", max: 30, window: time.Minute}
	forms := public.Group("/auth", formRequest, limiter.middleware())
	forms.POST("/register", registerAccount(db, m))
	forms.POST("/resend", requestToken(db, m, "verify"))
	forms.POST("/verify", verifyAccount(db))
	forms.POST("/forgot", requestToken(db, m, "reset"))
	forms.POST("/reset", resetPassword(db))
	api.PUT("/profile", updateProfile(db))
	api.GET("/profile/sessions", sessionSummary(db))
	api.POST("/profile/sessions/revoke-others", revokeOtherSessions(db))
	api.POST("/profile/password", (authLimiter{db: db, scope: "password-change", max: 10, window: time.Minute, accountScoped: true}).middleware(), changePassword(db))
	api.GET("/admin/accounts", listAccounts(db))
	api.POST("/admin/accounts/:id/approve", approveAccount(db))
}
