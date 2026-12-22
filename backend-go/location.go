package main

import (
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

func updateLocation(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if current(c).Role != "executor" {
			c.Status(403)
			return
		}
		var in struct {
			Latitude  *float64 `json:"latitude"`
			Longitude *float64 `json:"longitude"`
		}
		if c.ShouldBindJSON(&in) != nil || in.Latitude == nil || in.Longitude == nil || !(point{*in.Latitude, *in.Longitude}).valid() {
			c.Status(400)
			return
		}
		tx, e := db.Begin(c.Request.Context())
		if e != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(c.Request.Context())
		if e = lockSingleWorker(c.Request.Context(), tx, current(c).ID); e != nil {
			c.Status(500)
			return
		}
		if _, e := tx.Exec(c.Request.Context(), `UPDATE accounts SET location=ST_SetSRID(ST_MakePoint($1,$2),4326)::geography,location_updated_at=now() WHERE id=$3`, *in.Longitude, *in.Latitude, current(c).ID); e != nil {
			c.Status(500)
			return
		}
		if tx.Commit(c.Request.Context()) != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"saved": true})
	}
}
