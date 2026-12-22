package main

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 220, G: 50, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSanitizePhoto(t *testing.T) {
	marker := []byte("private appended metadata")
	raw := append(testPNG(t, 12, 8), marker...)
	p, err := sanitizePhoto(raw)
	if err != nil || p.mime != "image/png" || p.width != 12 || p.height != 8 || bytes.Contains(p.data, marker) || len(p.hash) != 64 {
		t.Fatalf("invalid processed photo: %v", err)
	}
	img, format, err := image.Decode(bytes.NewReader(p.data))
	if err != nil || format != "png" || img.Bounds().Dx() != 12 {
		t.Fatal("invalid sanitized image")
	}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, img, nil); err != nil {
		t.Fatal(err)
	}
	if p, err := sanitizePhoto(jpg.Bytes()); err != nil || p.mime != "image/jpeg" {
		t.Fatalf("JPEG not accepted: %v", err)
	}
	if _, err := sanitizePhoto(testPNG(t, 4097, 1)); err == nil {
		t.Fatal("oversized dimensions accepted")
	}
	for _, data := range [][]byte{nil, []byte("<svg/>"), testPNG(t, 5, 5)[:20], make([]byte, photoUploadLimit+1)} {
		if _, err := sanitizePhoto(data); err == nil {
			t.Fatal("invalid image accepted")
		}
	}
}

func TestPhotoPermissions(t *testing.T) {
	clientID, workerID := int64(1), int64(2)
	o := photoOrder{Status: "offered", Client: &clientID, Executor: &workerID}
	client, worker, admin := account{ID: 1, Role: "client"}, account{ID: 2, Role: "executor"}, account{ID: 3, Role: "admin"}
	if !o.writable(client) || o.writable(worker) || o.writable(admin) {
		t.Fatal("unexpected offer permissions")
	}
	o.Status = "accepted"
	if !o.writable(client) || !o.writable(worker) || o.writable(account{ID: 4, Role: "executor"}) {
		t.Fatal("unexpected accepted permissions")
	}
	o.Status = "completed"
	if o.writable(client) || o.writable(worker) {
		t.Fatal("completed photo list must be read-only")
	}
}
