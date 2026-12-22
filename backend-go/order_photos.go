package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	photoUploadLimit int64 = 5 * 1024 * 1024
	photoCountLimit        = 8
	maxPhotoPixels         = 12000000
)

var photoDecodeSlots = make(chan struct{}, 2)

type orderPhoto struct {
	ID        int64     `json:"id"`
	Kind      string    `json:"kind"`
	Mime      string    `json:"mime_type"`
	Width     int       `json:"width"`
	Height    int       `json:"height"`
	Bytes     int       `json:"size_bytes"`
	CreatedAt time.Time `json:"created_at"`
	Mine      bool      `json:"mine"`
}

type photoOrder struct {
	Status   string
	Client   *int64
	Executor *int64
}

func (o photoOrder) writable(a account) bool {
	switch o.Status {
	case "created", "offered":
		return a.Role == "client" && o.Client != nil && *o.Client == a.ID
	case "accepted", "on_the_way", "arrived", "in_progress", "awaiting_confirmation":
		return a.Role == "client" && o.Client != nil && *o.Client == a.ID ||
			a.Role == "executor" && o.Executor != nil && *o.Executor == a.ID
	default:
		return false
	}
}

func migratePhotos(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
CREATE TABLE IF NOT EXISTS order_photos (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 order_id bigint NOT NULL REFERENCES orders(id),
 uploader_id bigint NOT NULL REFERENCES accounts(id),
 kind text NOT NULL CHECK(kind IN ('issue','result')),
 mime_type text NOT NULL CHECK(mime_type IN ('image/jpeg','image/png')),
 width integer NOT NULL CHECK(width BETWEEN 1 AND 4096),
 height integer NOT NULL CHECK(height BETWEEN 1 AND 4096),
 sha256 text NOT NULL CHECK(length(sha256)=64),
 data bytea NOT NULL CHECK(octet_length(data) BETWEEN 1 AND 5242880),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 CHECK(width::bigint*height<=12000000),
 UNIQUE(order_id,uploader_id,sha256)
);
CREATE INDEX IF NOT EXISTS order_photos_order_idx ON order_photos(order_id,id);`)
	return err
}

type sanitizedPhoto struct {
	data          []byte
	mime, hash    string
	width, height int
}

type photoBuffer struct{ bytes.Buffer }

func (b *photoBuffer) Write(p []byte) (int, error) {
	if int64(b.Len())+int64(len(p)) > photoUploadLimit {
		return 0, errors.New("encoded photo exceeds limit")
	}
	return b.Buffer.Write(p)
}

// Header validation limits decoded memory before decoding. Re-encoding
// discards EXIF/GPS, user filenames and arbitrary appended file contents.
func sanitizePhoto(raw []byte) (sanitizedPhoto, error) {
	var out sanitizedPhoto
	if len(raw) == 0 || int64(len(raw)) > photoUploadLimit {
		return out, errors.New("Размер фотографии должен быть не более 5 МБ")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (format != "jpeg" && format != "png") {
		return out, errors.New("Поддерживаются только фотографии JPEG и PNG")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 4096 || cfg.Height > 4096 || int64(cfg.Width)*int64(cfg.Height) > maxPhotoPixels {
		return out, errors.New("Разрешение фотографии слишком велико (до 4096×4096 и 12 Мп)")
	}
	img, decodedFormat, err := image.Decode(bytes.NewReader(raw))
	if err != nil || decodedFormat != format || img.Bounds().Dx() != cfg.Width || img.Bounds().Dy() != cfg.Height {
		return out, errors.New("Файл фотографии повреждён")
	}
	var encoded photoBuffer
	switch format {
	case "jpeg":
		out.mime = "image/jpeg"
		err = jpeg.Encode(&encoded, img, &jpeg.Options{Quality: 85})
	case "png":
		out.mime = "image/png"
		encoder := png.Encoder{CompressionLevel: png.DefaultCompression}
		err = encoder.Encode(&encoded, img)
	}
	if err != nil || int64(encoded.Len()) > photoUploadLimit {
		return out, errors.New("Не удалось обработать фото до 5 МБ. Уменьшите его размер")
	}
	sum := sha256.Sum256(raw)
	out.data, out.hash = encoded.Bytes(), hex.EncodeToString(sum[:])
	out.width, out.height = cfg.Width, cfg.Height
	return out, nil
}

type photoReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func loadPhotoOrder(ctx context.Context, db photoReader, a account, id int64, lock string) (photoOrder, error) {
	var o photoOrder
	err := db.QueryRow(ctx, "SELECT status,client_id,executor_id FROM orders WHERE "+orderAccess+" AND id=$3"+lock, a.Role, a.ID, id).Scan(&o.Status, &o.Client, &o.Executor)
	return o, err
}

func photoOrderID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id < 1 {
		badInput(c, "Некорректный номер заказа")
		return 0, false
	}
	return id, true
}

func photoError(c *gin.Context, e error) {
	if errors.Is(e, pgx.ErrNoRows) {
		c.JSON(404, gin.H{"error": "Заказ или фотография не найдены"})
	} else {
		c.JSON(500, gin.H{"error": "Не удалось выполнить операцию с фотографией"})
	}
}

const photoFields = "id,kind,mime_type,width,height,octet_length(data),created_at,uploader_id=$2"

func scanPhoto(row scanner) (orderPhoto, error) {
	var p orderPhoto
	err := row.Scan(&p.ID, &p.Kind, &p.Mime, &p.Width, &p.Height, &p.Bytes, &p.CreatedAt, &p.Mine)
	return p, err
}

// Update the inbox only for the other participant, while all authorized
// viewers (including admin and other tabs of the uploader) get an invalidation.
func notifyPhoto(ctx context.Context, tx pgx.Tx, o photoOrder, orderID, uploaderID int64, added bool) error {
	if added {
		if _, err := tx.Exec(ctx, `INSERT INTO notifications(account_id,kind,entity_id,message)
 SELECT id,'order',$1::bigint,'Заказ #'||($1::bigint)::text||': добавлена фотография' FROM accounts
 WHERE id<>$2 AND (id=$3 OR id=$4)`, orderID, uploaderID, o.Client, o.Executor); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `SELECT pg_notify('platform_live',id::text) FROM accounts
 WHERE id=$1 OR id=$2 OR role='admin'`, o.Client, o.Executor)
	return err
}

func photoRoutes(api *gin.RouterGroup, db *pgxpool.Pool) {
	api.GET("/orders/:id/photos", func(c *gin.Context) {
		id, ok := photoOrderID(c)
		if !ok {
			return
		}
		ctx, a := c.Request.Context(), current(c)
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		o, err := loadPhotoOrder(ctx, tx, a, id, " FOR SHARE")
		if err != nil {
			photoError(c, err)
			return
		}
		rows, err := tx.Query(ctx, "SELECT "+photoFields+" FROM order_photos WHERE order_id=$1 ORDER BY id", id, a.ID)
		if err != nil {
			photoError(c, err)
			return
		}
		photos := []orderPhoto{}
		for rows.Next() {
			p, e := scanPhoto(rows)
			if e != nil {
				rows.Close()
				photoError(c, e)
				return
			}
			photos = append(photos, p)
		}
		rows.Close()
		if rows.Err() != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(200, gin.H{"photos": photos, "writable": o.writable(a), "limit": photoCountLimit})
	})
	api.POST("/orders/:id/photos", uploadPhoto(db))
	api.GET("/orders/:id/photos/:photo", readPhoto(db))
	api.DELETE("/orders/:id/photos/:photo", deletePhoto(db))
}

func uploadPhoto(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := photoOrderID(c)
		if !ok {
			return
		}
		ctx, a := c.Request.Context(), current(c)
		o, err := loadPhotoOrder(ctx, db, a, id, "")
		if err != nil {
			photoError(c, err)
			return
		}
		if !o.writable(a) {
			c.JSON(409, gin.H{"error": "Добавление фотографий к этому заказу недоступно"})
			return
		}
		select {
		case photoDecodeSlots <- struct{}{}:
			defer func() { <-photoDecodeSlots }()
		default:
			c.JSON(429, gin.H{"error": "Сервер обрабатывает фотографии. Попробуйте чуть позже"})
			return
		}
		raw, err := io.ReadAll(io.LimitReader(c.Request.Body, photoUploadLimit+1))
		if err != nil || int64(len(raw)) > photoUploadLimit {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "Размер фотографии должен быть не более 5 МБ"})
			return
		}
		photo, err := sanitizePhoto(raw)
		if err != nil {
			c.JSON(422, gin.H{"error": err.Error()})
			return
		}
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		// Recheck on the locked row after decoding. The order can be
		// completed or reassigned while a file is being uploaded.
		o, err = loadPhotoOrder(ctx, tx, a, id, " FOR UPDATE")
		if err != nil {
			photoError(c, err)
			return
		}
		if !o.writable(a) {
			c.JSON(409, gin.H{"error": "Заказ изменился. Обновите заявку"})
			return
		}
		existing, err := scanPhoto(tx.QueryRow(ctx, "SELECT "+photoFields+" FROM order_photos WHERE order_id=$1 AND uploader_id=$2 AND sha256=$3", id, a.ID, photo.hash))
		if err == nil {
			if tx.Commit(ctx) != nil {
				c.Status(500)
				return
			}
			c.JSON(200, existing)
			return
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			photoError(c, err)
			return
		}
		var count int
		if err = tx.QueryRow(ctx, "SELECT count(*) FROM order_photos WHERE order_id=$1", id).Scan(&count); err != nil {
			photoError(c, err)
			return
		}
		if count >= photoCountLimit {
			c.JSON(409, gin.H{"error": "К одному заказу можно прикрепить до 8 фотографий"})
			return
		}
		kind := "issue"
		if a.Role == "executor" {
			kind = "result"
		}
		p, err := scanPhoto(tx.QueryRow(ctx, `INSERT INTO order_photos(order_id,uploader_id,kind,mime_type,width,height,sha256,data)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8) RETURNING `+photoFields, id, a.ID, kind, photo.mime, photo.width, photo.height, photo.hash, photo.data))
		if err != nil {
			photoError(c, err)
			return
		}
		if err = notifyPhoto(ctx, tx, o, id, a.ID, true); err != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(201, p)
	}
}

func parsePhotoIDs(c *gin.Context) (int64, int64, bool) {
	id, ok := photoOrderID(c)
	if !ok {
		return 0, 0, false
	}
	photo, err := strconv.ParseInt(c.Param("photo"), 10, 64)
	if err != nil || photo < 1 {
		badInput(c, "Некорректный номер фотографии")
		return 0, 0, false
	}
	return id, photo, true
}

func readPhoto(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, photo, ok := parsePhotoIDs(c)
		if !ok {
			return
		}
		a := current(c)
		var data []byte
		var mime string
		err := db.QueryRow(c.Request.Context(), `SELECT p.data,p.mime_type FROM order_photos p JOIN orders o ON o.id=p.order_id
 WHERE `+orderAccess+" AND o.id=$3 AND p.id=$4", a.Role, a.ID, id, photo).Scan(&data, &mime)
		if err != nil {
			photoError(c, err)
			return
		}
		ext := "jpg"
		if mime == "image/png" {
			ext = "png"
		}
		c.Header("Cache-Control", "private, no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
		c.Header("Content-Disposition", fmt.Sprintf("inline; filename=photo-%d.%s", photo, ext))
		c.Data(200, mime, data)
	}
}

func deletePhoto(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, photo, ok := parsePhotoIDs(c)
		if !ok {
			return
		}
		ctx, a := c.Request.Context(), current(c)
		tx, err := db.Begin(ctx)
		if err != nil {
			c.Status(500)
			return
		}
		defer tx.Rollback(ctx)
		o, err := loadPhotoOrder(ctx, tx, a, id, " FOR UPDATE")
		if err != nil {
			photoError(c, err)
			return
		}
		if !o.writable(a) {
			c.JSON(409, gin.H{"error": "Изменение фотографий к этому заказу недоступно"})
			return
		}
		tag, err := tx.Exec(ctx, "DELETE FROM order_photos WHERE order_id=$1 AND id=$2 AND uploader_id=$3", id, photo, a.ID)
		if err != nil {
			photoError(c, err)
			return
		}
		if tag.RowsAffected() != 1 {
			c.Status(404)
			return
		}
		if err = notifyPhoto(ctx, tx, o, id, a.ID, false); err != nil || tx.Commit(ctx) != nil {
			c.Status(500)
			return
		}
		c.JSON(200, gin.H{"deleted": true})
	}
}
