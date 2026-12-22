package main

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Each replica uses the same fixed-window counter. When the limit is reached,
// ON CONFLICT does not update the row. The key contains no raw IP or email.
type authLimiter struct {
	db            *pgxpool.Pool
	scope         string
	max           int
	window        time.Duration
	accountScoped bool
}

func (l authLimiter) allow(ctx context.Context, identity string) (bool, error) {
	tag, err := l.db.Exec(ctx, `
INSERT INTO auth_rate_windows(key,hits,expires_at) VALUES($1,1,statement_timestamp()+make_interval(secs=>$3))
ON CONFLICT(key) DO UPDATE SET
 hits=CASE WHEN auth_rate_windows.expires_at<=statement_timestamp() THEN 1 ELSE auth_rate_windows.hits+1 END,
 expires_at=CASE WHEN auth_rate_windows.expires_at<=statement_timestamp() THEN EXCLUDED.expires_at ELSE auth_rate_windows.expires_at END
WHERE auth_rate_windows.expires_at<=statement_timestamp() OR auth_rate_windows.hits<$2`,
		digest(l.scope+"\x00"+identity), l.max, l.window.Seconds())
	return tag.RowsAffected() == 1, err
}

func (l authLimiter) middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		identity := c.ClientIP()
		if l.accountScoped {
			identity = strconv.FormatInt(current(c).ID, 10)
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		allowed, err := l.allow(ctx, identity)
		cancel()
		if err != nil {
			c.AbortWithStatusJSON(503, gin.H{"error": "Проверка лимита временно недоступна"})
			return
		}
		if !allowed {
			c.Header("Retry-After", strconv.Itoa(int(l.window.Seconds())))
			c.AbortWithStatusJSON(429, gin.H{"error": "Слишком много попыток. Попробуйте позже."})
			return
		}
		c.Next()
	}
}

func formRequest(c *gin.Context) {
	if c.GetHeader("X-Platform-Request") != "1" {
		c.AbortWithStatus(403)
		return
	}
	c.Next()
}

// Account-address quotas are independent of source IP and shared by replicas
// via the existing database windows. All identities use the same normalized
// address, including unknown accounts; no raw address is stored as a key.
func loginTargetQuota(ctx context.Context, db *pgxpool.Pool, email string) (bool, error) {
	check, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return (authLimiter{db: db, scope: "login-target", max: 20, window: time.Minute}).allow(check, email)
}

func mailTargetQuota(ctx context.Context, db *pgxpool.Pool, email, purpose string) (bool, error) {
	check, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	short := authLimiter{db: db, scope: "mail-target-minute-" + purpose, max: 1, window: time.Minute}
	long := authLimiter{db: db, scope: "mail-target-quarter-" + purpose, max: 3, window: 15 * time.Minute}
	ok, err := short.allow(check, email)
	if err != nil || !ok {
		return ok, err
	}
	return long.allow(check, email)
}

func quotaUnavailable(c *gin.Context) {
	c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Проверка лимита временно недоступна"})
}
