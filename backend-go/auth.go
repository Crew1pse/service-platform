package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

type account struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Role  string `json:"role"`
	Email string `json:"email"`
	Phone string `json:"phone"`
}

func current(c *gin.Context) account { return c.MustGet("account").(account) }
func digest(s string) string         { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
func setSession(c *gin.Context, value string, maxAge int) {
	c.SetSameSite(http.SameSiteStrictMode)
	c.SetCookie("session", value, maxAge, "/", "", os.Getenv("SECURE_COOKIE") == "true", true)
}

// This optional binding detects a browser tab whose shared session cookie
// was replaced by a login from another tab. It never authenticates the tab:
// the authenticated account still comes exclusively from the session lookup.
func accountBindingMatches(values []string, id int64) bool {
	return len(values) == 0 || (len(values) == 1 && values[0] == strconv.FormatInt(id, 10))
}

func auth(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		token, err := c.Cookie("session")
		var a account
		if err != nil || !validToken(token) {
			c.AbortWithStatusJSON(401, gin.H{"error": "Войдите в аккаунт"})
			return
		}
		check, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		err = db.QueryRow(check, `SELECT u.id,u.name,u.role,u.email,u.phone FROM sessions s JOIN accounts u ON u.id=s.account_id
 WHERE s.token=$1 AND s.expires_at>now() AND u.email_verified AND u.approved`, digest(token)).Scan(&a.ID, &a.Name, &a.Role, &a.Email, &a.Phone)
		cancel()
		if errors.Is(err, pgx.ErrNoRows) {
			c.AbortWithStatusJSON(401, gin.H{"error": "Сессия истекла. Войдите снова"})
			return
		}
		if err != nil {
			c.AbortWithStatusJSON(503, gin.H{"error": "Проверка сессии временно недоступна"})
			return
		}
		// Images and EventSource cannot attach the header. Check the same binding
		// via a query value only on these GET routes, never as authentication.
		resourceBindingOK := true
		if c.Request.Method == http.MethodGet && (c.FullPath() == "/api/v1/events" || c.FullPath() == "/api/v1/orders/:id/photos/:photo") {
			resourceBindingOK = accountBindingMatches(c.Request.URL.Query()["account_context"], a.ID)
		}
		if !accountBindingMatches(c.Request.Header.Values("X-Platform-Account"), a.ID) || !resourceBindingOK {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Аккаунт в другой вкладке изменился. Войдите снова", "code": "account_changed"})
			return
		}
		if c.Request.Method != "GET" && c.GetHeader("X-Platform-Request") != "1" {
			c.AbortWithStatus(403)
			return
		}
		c.Set("account", a)
		c.Next()
	}
}

// A fixed non-account hash reduces user enumeration through login timing.
var timingHash, _ = bcrypt.GenerateFromPassword([]byte("unused-timing-value"), bcrypt.DefaultCost)

func login(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		var in struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		if c.ShouldBindJSON(&in) != nil {
			c.Status(400)
			return
		}
		email, ok := normalizedEmail(in.Email)
		if !ok || len(in.Password) > 72 {
			c.JSON(401, gin.H{"error": "Неверные данные входа"})
			return
		}
		ctx := c.Request.Context()
		allowed, err := loginTargetQuota(ctx, db, email)
		if err != nil {
			quotaUnavailable(c)
			return
		}
		if !allowed {
			c.Header("Retry-After", "60")
			c.JSON(http.StatusTooManyRequests, gin.H{"error": "Слишком много попыток. Попробуйте позже."})
			return
		}
		var a account
		var hash string
		var verified, approved bool
		err = db.QueryRow(ctx, `SELECT id,name,role,email,phone,password_hash,email_verified,approved FROM accounts WHERE email=$1`, email).Scan(&a.ID, &a.Name, &a.Role, &a.Email, &a.Phone, &hash, &verified, &approved)
		if errors.Is(err, pgx.ErrNoRows) {
			_ = bcrypt.CompareHashAndPassword(timingHash, []byte(in.Password))
			c.JSON(401, gin.H{"error": "Неверные данные входа"})
			return
		}
		if err != nil {
			c.Status(500)
			return
		}
		if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) != nil {
			c.JSON(401, gin.H{"error": "Неверные данные входа"})
			return
		}
		if !verified {
			c.JSON(403, gin.H{"error": "Подтвердите адрес электронной почты"})
			return
		}
		if !approved {
			c.JSON(403, gin.H{"error": "Аккаунт исполнителя ожидает одобрения администратора"})
			return
		}

		// Serialize login against password resets so stale credentials cannot
		// create a fresh session after all sessions have been revoked.
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		var freshHash string
		err = tx.QueryRow(ctx, `SELECT password_hash,name,role,email,phone FROM accounts WHERE id=$1 AND email_verified AND approved FOR UPDATE`, a.ID).Scan(&freshHash, &a.Name, &a.Role, &a.Email, &a.Phone)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			c.JSON(503, gin.H{"error": "Вход временно недоступен. Повторите позже"})
			return
		}
		if errors.Is(err, pgx.ErrNoRows) || freshHash != hash {
			c.JSON(401, gin.H{"error": "Данные входа изменились. Повторите вход"})
			return
		}
		token, err := randomToken()
		if err != nil {
			c.Status(500)
			return
		}
		oldCookie, _ := c.Cookie("session")
		if validToken(oldCookie) {
			if _, err = tx.Exec(ctx, `DELETE FROM sessions WHERE token=$1`, digest(oldCookie)); err != nil {
				c.Status(500)
				return
			}
		}
		if err = trimSessions(ctx, tx, a.ID); err != nil {
			c.Status(500)
			return
		}
		if _, err = tx.Exec(ctx, `INSERT INTO sessions(token,account_id,expires_at) VALUES($1,$2,clock_timestamp()+interval '1 day')`, digest(token), a.ID); err != nil {
			c.Status(500)
			return
		}
		if tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		setSession(c, token, 86400)
		c.JSON(200, a)
	}
}
func logout(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		token, _ := c.Cookie("session")
		if _, e := db.Exec(c.Request.Context(), `DELETE FROM sessions WHERE token=$1`, digest(token)); e != nil {
			c.Status(500)
			return
		}
		setSession(c, "", -1)
		c.JSON(200, gin.H{"ok": true})
	}
}
