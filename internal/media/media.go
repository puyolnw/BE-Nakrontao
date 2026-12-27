// Package media stores admin-uploaded images on local disk (scope 2.6, 7.2).
package media

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/reclover/sinakhontao/internal/auth"
	"github.com/reclover/sinakhontao/internal/httpx"
)

const maxUpload = 8 << 20

var allowed = map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp"}

type Handler struct {
	Dir string
	DB  *pgxpool.Pool // nil in tests: uploads are then not recorded
}

func (h *Handler) audit(r *http.Request, kind, url string) {
	if u := auth.FromContext(r.Context()); u != nil && h.DB != nil {
		auth.Audit(r.Context(), h.DB, u.ID, "upload", kind, 0, map[string]string{"url": url})
	}
}

// One decoded picture can take 100 MB, so pictures are cleaned one at a time.
var decoding sync.Mutex

func (h *Handler) Upload(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload+1024)
	f, _, err := r.FormFile("file")
	if err != nil {
		return httpx.BadRequest("file field is required (max 8 MB)")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxUpload+1))
	if err != nil || len(raw) > maxUpload {
		return httpx.BadRequest("file field is required (max 8 MB)")
	}
	// Trust the bytes, not the client's declared type or filename.
	ext, ok := allowed[http.DetectContentType(raw)]
	if !ok {
		return httpx.BadRequest("only JPEG, PNG or WebP images are allowed")
	}
	decoding.Lock()
	clean, err := Sanitize(ext, raw)
	decoding.Unlock()
	if err != nil {
		return httpx.BadRequest(err.Error())
	}
	name := make([]byte, 16)
	rand.Read(name)
	fname := hex.EncodeToString(name) + ext
	if err := os.MkdirAll(h.Dir, 0o750); err != nil {
		return err
	}
	out, err := os.OpenFile(filepath.Join(h.Dir, fname), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := out.Write(clean); err != nil {
		os.Remove(out.Name())
		return err
	}
	h.audit(r, "image", "/uploads/"+fname)
	return httpx.JSON(w, http.StatusCreated, map[string]string{"url": "/uploads/" + fname})
}

const maxVideoUpload = 500 << 20 // 500 MB; the proxies in front (web/scripts/caddyfile.mjs, deploy/Caddyfile) allow a little more

var allowedVideo = map[string]string{
	"video/mp4":  ".mp4",
	"video/webm": ".webm",
}

// detectVideoExt inspects the container magic bytes (ISO BMFF ftyp for mp4/mov, EBML for webm).
func detectVideoExt(head []byte) (string, bool) {
	if len(head) >= 12 && string(head[4:8]) == "ftyp" {
		brand := string(head[8:12])
		if brand == "qt  " {
			return ".mov", true
		}
		return ".mp4", true
	}
	if len(head) >= 4 && head[0] == 0x1A && head[1] == 0x45 && head[2] == 0xDF && head[3] == 0xA3 {
		return ".webm", true
	}
	if ext, ok := allowedVideo[http.DetectContentType(head)]; ok {
		return ext, true
	}
	return "", false
}

// UploadVideo streams an admin-uploaded MP4/WebM/MOV file into <Dir>/videos/ without holding the whole file in RAM.
func (h *Handler) UploadVideo(w http.ResponseWriter, r *http.Request) error {
	// 500 MB over a village connection takes many minutes, longer than the server's normal limit.
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(60 * time.Minute))
	rc.SetWriteDeadline(time.Now().Add(61 * time.Minute))
	r.Body = http.MaxBytesReader(w, r.Body, maxVideoUpload+1<<20)
	f, err := filePart(r)
	if err != nil {
		return httpx.BadRequest("กรุณาเลือกไฟล์วิดีโอ (สูงสุด 500 MB)")
	}
	defer f.Close()

	head := make([]byte, 512)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return httpx.BadRequest("อ่านไฟล์วิดีโอไม่สำเร็จ")
	}
	head = head[:n]
	ext, ok := detectVideoExt(head)
	if !ok {
		return httpx.BadRequest("รองรับเฉพาะไฟล์วิดีโอ MP4, WebM หรือ MOV เท่านั้น")
	}

	name := make([]byte, 16)
	rand.Read(name)
	fname := hex.EncodeToString(name) + ext
	vidDir := filepath.Join(h.Dir, "videos")
	if err := os.MkdirAll(vidDir, 0o750); err != nil {
		return err
	}
	out, err := os.OpenFile(filepath.Join(vidDir, fname), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o640)
	if err != nil {
		return err
	}
	defer out.Close()

	written, err := out.Write(head)
	if err != nil {
		os.Remove(out.Name())
		return err
	}
	rest, err := io.Copy(out, io.LimitReader(f, maxVideoUpload-int64(written)+1))
	var tooBig *http.MaxBytesError
	if err != nil && !errors.As(err, &tooBig) {
		out.Close()
		os.Remove(out.Name())
		if errors.Is(err, syscall.ENOSPC) {
			return httpx.BadRequest("พื้นที่เก็บไฟล์บนเซิร์ฟเวอร์เต็ม แจ้งผู้ดูแลระบบ")
		}
		return err
	}
	if tooBig != nil || int64(written)+rest > maxVideoUpload {
		out.Close()
		os.Remove(out.Name())
		return httpx.BadRequest("ไฟล์วิดีโอใหญ่เกิน 500 MB (แนะนำบีบอัดเป็น 720p H.264 ก่อนอัปโหลด)")
	}
	if !playable(out, ext) {
		out.Close()
		os.Remove(out.Name())
		return httpx.BadRequest("ไฟล์วิดีโอเสีย หรือไม่ใช่ไฟล์วิดีโอจริง")
	}
	h.audit(r, "video", "/uploads/videos/"+fname)
	return httpx.JSON(w, http.StatusCreated, map[string]string{"url": "/uploads/videos/" + fname})
}

// filePart returns the "file" field straight from the request, so a big video is written to disk once
// instead of being spooled to a temporary file first.
func filePart(r *http.Request) (io.ReadCloser, error) {
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, err
	}
	for {
		p, err := mr.NextPart()
		if err != nil {
			return nil, err
		}
		if p.FormName() == "file" {
			return p, nil
		}
	}
}

// playable walks the top-level boxes of an MP4/MOV file: without "moov" (the index) and "mdat"
// (the pictures) no player can open it. WebM is only checked by its signature.
func playable(f io.ReadSeeker, ext string) bool {
	if ext == ".webm" {
		return true
	}
	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return false
	}
	var moov, mdat bool
	for at := int64(0); at+8 <= end; {
		var hd [16]byte
		if _, err := f.Seek(at, io.SeekStart); err != nil {
			return false
		}
		n, _ := io.ReadFull(f, hd[:])
		if n < 8 {
			return false
		}
		size := int64(binary.BigEndian.Uint32(hd[:4]))
		if size == 1 && n == 16 {
			size = int64(binary.BigEndian.Uint64(hd[8:]))
		} else if size == 0 {
			size = end - at
		}
		if size < 8 || size > end-at {
			return false
		}
		switch string(hd[4:8]) {
		case "moov":
			moov = true
		case "mdat":
			mdat = true
		}
		at += size
	}
	return moov && mdat
}

const maxPixels = 25_000_000 // decoding is bounded so a small file cannot exhaust memory

// Sanitize removes metadata (EXIF GPS position, camera serial, author) before an image is published.
// JPEG and PNG are decoded and re-encoded, which also drops anything appended after the image data;
// WebP keeps its pixel chunks and loses EXIF/XMP.
func Sanitize(ext string, b []byte) ([]byte, error) {
	if ext == ".webp" {
		return stripWebP(b)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, errors.New("the image could not be read")
	}
	if cfg.Width*cfg.Height > maxPixels {
		return nil, errors.New("image is too large (max 25 megapixels)")
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, errors.New("the image could not be read")
	}
	var out bytes.Buffer
	if ext == ".png" {
		err = png.Encode(&out, img)
	} else {
		err = jpeg.Encode(&out, img, &jpeg.Options{Quality: 88})
	}
	return out.Bytes(), err
}

// stripWebP rewrites a RIFF/WEBP file without its EXIF and XMP chunks and clears their VP8X flags.
func stripWebP(b []byte) ([]byte, error) {
	bad := errors.New("the image could not be read")
	if len(b) < 12 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		return nil, bad
	}
	out := append([]byte("RIFF"), 0, 0, 0, 0, 'W', 'E', 'B', 'P')
	picture := false
	for i := 12; i < len(b); {
		if i+8 > len(b) {
			return nil, bad
		}
		id := string(b[i : i+4])
		size := int(binary.LittleEndian.Uint32(b[i+4 : i+8]))
		end := i + 8 + size + size%2
		if size < 0 || end > len(b) {
			return nil, bad
		}
		chunk := append([]byte(nil), b[i:end]...)
		switch data := b[i+8 : i+8+size]; id {
		case "VP8 ": // lossy: frame tag, then a fixed start code
			picture = picture || len(data) > 10 && data[3] == 0x9d && data[4] == 0x01 && data[5] == 0x2a
		case "VP8L": // lossless
			picture = picture || len(data) > 5 && data[0] == 0x2f
		case "ANMF":
			picture = picture || len(data) > 24
		}
		switch id {
		case "EXIF", "XMP ":
		case "VP8X":
			if len(chunk) > 8 {
				chunk[8] &^= 0x08 | 0x04 // EXIF and XMP present flags
			}
			out = append(out, chunk...)
		default:
			out = append(out, chunk...)
		}
		i = end
	}
	if !picture {
		return nil, bad
	}
	binary.LittleEndian.PutUint32(out[4:8], uint32(len(out)-8))
	return out, nil
}

// Serve exposes uploaded files without directory listing.
func (h *Handler) Serve() http.Handler {
	fs := http.StripPrefix("/uploads/", http.FileServer(http.Dir(h.Dir)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/uploads/" || r.URL.Path[len(r.URL.Path)-1] == '/' {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/uploads/videos/") {
			// A phone on a slow line reads a long video for much longer than the normal reply limit.
			http.NewResponseController(w).SetWriteDeadline(time.Now().Add(60 * time.Minute))
		}
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		w.Header().Set("Content-Security-Policy", "default-src 'none'")
		fs.ServeHTTP(w, r)
	})
}
