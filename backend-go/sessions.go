package main

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Each successful login leaves at most this many active sessions. Login and
// revocation serialize on the account row, even across API replicas.
const maxAccountSessions = 10

func trimSessions(ctx context.Context, tx pgx.Tx, accountID int64) error {
	_, err := tx.Exec(ctx, `
DELETE FROM sessions WHERE account_id=$1 AND (
	expires_at<=clock_timestamp() OR token IN (
		SELECT token FROM sessions WHERE account_id=$1 AND expires_at>clock_timestamp()
		ORDER BY expires_at DESC, token DESC OFFSET $2
	)
)`, accountID, maxAccountSessions-1)
	return err
}

type sessionInfo struct {
	Active int `json:"active"`
	Limit  int `json:"limit"`
}

func sessionSummary(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		info := sessionInfo{Limit: maxAccountSessions}
		if err := db.QueryRow(c.Request.Context(), `
SELECT count(*) FROM sessions WHERE account_id=$1 AND expires_at>clock_timestamp()`, current(c).ID).Scan(&info.Active); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Не удалось получить сведения о сессиях"})
			return
		}
		c.JSON(http.StatusOK, info)
	}
}

// The caller holds the account row lock. Verify that a request which was
// authenticated before acquiring it still has a valid session.
func lockedSessionValid(ctx context.Context, tx pgx.Tx, accountID int64, token string) (bool, error) {
	if !validToken(token) {
		return false, nil
	}
	var exists bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sessions WHERE account_id=$1 AND token=$2 AND expires_at>clock_timestamp())`,
		accountID, digest(token)).Scan(&exists)
	return exists, err
}

// Recheck the caller after acquiring the same lock as login/password reset.
// A request authenticated before a concurrent revocation must not revoke a
// more recent login. No token, digest, IP address or device data is returned.
func revokeOtherSessions(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		id := current(c).ID
		token, err := c.Cookie("session")
		if err != nil || !validToken(token) {
			c.Status(http.StatusUnauthorized)
			return
		}
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		defer tx.Rollback(ctx)
		var accountID int64
		err = tx.QueryRow(ctx, `SELECT id FROM accounts WHERE id=$1 AND approved AND email_verified FOR UPDATE`, id).Scan(&accountID)
		if errors.Is(err, pgx.ErrNoRows) {
			c.Status(http.StatusUnauthorized)
			return
		}
		if err != nil {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		exists, err := lockedSessionValid(ctx, tx, id, token)
		if err != nil {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		if !exists {
			c.Status(http.StatusUnauthorized)
			return
		}
		tag, err := tx.Exec(ctx, `DELETE FROM sessions WHERE account_id=$1 AND token<>$2`, id, digest(token))
		if err != nil {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		if tag.RowsAffected() > 0 {
			if err = auditAccount(ctx, tx, id, &id, "other_sessions_revoked"); err != nil {
				c.Status(http.StatusServiceUnavailable)
				return
			}
		}
		if err = tx.Commit(ctx); err != nil {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		c.JSON(http.StatusOK, sessionInfo{Active: 1, Limit: maxAccountSessions})
	}
}
