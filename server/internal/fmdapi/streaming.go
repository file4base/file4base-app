package fmdapi

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"mime"
	"net/http"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/file4base/file4base-app/server/internal/containermeta"
	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/repetition"
)

const (
	streamingPrefix  = "/Streaming/MainDB/"
	streamingCookie  = "X-FMS-Session-Key"
	redirectBody     = "<html><head><title>Moved Temporarily</title></head><body><h1>302 Moved Temporarily</h1></body></html>"
	unauthorizedBody = "<html><head><title>Unauthorized</title></head><body><h1>401 Unauthorized</h1></body></html>"
)

// IsStreamingPath reports whether path is a FileMaker container streaming URL.
func IsStreamingPath(p string) bool {
	return strings.HasPrefix(p, streamingPrefix)
}

func newStreamKey() []byte {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return key
}

type streamTokenPayload struct {
	Database      string `json:"d"`
	Table         string `json:"t"`
	RowID         string `json:"r"`
	Field         string `json:"f"`
	Exp           int64  `json:"e,omitempty"`
	SessionHash   string `json:"sh,omitempty"`
	SessionGlobal bool   `json:"sg,omitempty"`
}

func (h *Handler) streamTokenTTL() time.Duration {
	if h != nil && h.deps.Sessions != nil {
		if ttl := h.deps.Sessions.DataAPITTL(); ttl > 0 {
			return ttl
		}
	}
	return 15 * time.Minute
}

func (h *Handler) signPayload(raw []byte) string {
	mac := hmac.New(sha256.New, h.streamKey)
	_, _ = mac.Write(raw)
	sig := mac.Sum(nil)[:16]
	return base64.RawURLEncoding.EncodeToString(raw) + "~" + base64.RawURLEncoding.EncodeToString(sig)
}

func (h *Handler) verifyPayload(token string) ([]byte, bool) {
	encPayload, encSig, ok := strings.Cut(token, "~")
	if !ok || encPayload == "" || encSig == "" {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(encPayload)
	if err != nil {
		return nil, false
	}
	gotSig, err := base64.RawURLEncoding.DecodeString(encSig)
	if err != nil {
		return nil, false
	}
	mac := hmac.New(sha256.New, h.streamKey)
	_, _ = mac.Write(raw)
	wantSig := mac.Sum(nil)[:16]
	if !hmac.Equal(gotSig, wantSig) {
		return nil, false
	}
	return raw, true
}

// containerURL builds the streaming download URL for a non-empty container cell.
func (h *Handler) containerURL(r *http.Request, database, table, rowID, fieldKey, filename, mimeType string) string {
	return h.containerURLForSession(r, database, table, rowID, fieldKey, filename, mimeType, "", false)
}

func (h *Handler) containerURLForSession(
	r *http.Request,
	database, table, rowID, fieldKey, filename, mimeType, sessionHash string,
	sessionGlobal bool,
) string {
	raw, _ := json.Marshal(streamTokenPayload{
		Database:      database,
		Table:         table,
		RowID:         rowID,
		Field:         fieldKey,
		Exp:           time.Now().Add(h.streamTokenTTL()).Unix(),
		SessionHash:   sessionHash,
		SessionGlobal: sessionGlobal,
	})
	tok := h.signPayload(raw)
	ext := containerExtension(filename, mimeType)
	scheme := "https"
	if r != nil && r.TLS == nil && !strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "http"
	}
	host := "localhost"
	if r != nil && r.Host != "" {
		host = r.Host
	}
	return scheme + "://" + host + streamingPrefix + tok + ext + "?RCType=EmbeddedRCFileProcessor"
}

func containerExtension(filename, mimeType string) string {
	if ext := strings.ToLower(strings.TrimSpace(filepath.Ext(filename))); ext != "" && len(ext) <= 10 {
		return ext
	}
	switch strings.ToLower(strings.TrimSpace(strings.Split(mimeType, ";")[0])) {
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/jpeg":
		return ".jpg"
	case "application/pdf":
		return ".pdf"
	case "text/plain":
		return ".txt"
	}
	if mimeType != "" {
		if exts, err := mime.ExtensionsByType(mimeType); err == nil && len(exts) > 0 {
			return exts[0]
		}
	}
	return ".bin"
}

func (h *Handler) issueStreamingCookie() string {
	var nonce [12]byte
	_, _ = rand.Read(nonce[:])
	raw := append([]byte(strconv.FormatInt(time.Now().Unix(), 10)+":"), nonce[:]...)
	return h.signPayload(raw)
}

func (h *Handler) validStreamingCookie(r *http.Request) bool {
	c, err := r.Cookie(streamingCookie)
	if err != nil || c.Value == "" {
		return false
	}
	_, ok := h.verifyPayload(c.Value)
	return ok
}

func (h *Handler) serveStreaming(w http.ResponseWriter, r *http.Request, reqPath string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, errMethodNotAllowed)
		return
	}
	seg := path.Base(strings.TrimPrefix(reqPath, streamingPrefix))
	tok := seg
	if dot := strings.LastIndexByte(seg, '.'); dot > 0 {
		tok = seg[:dot]
	}
	raw, ok := h.verifyPayload(tok)
	if !ok {
		writeNotFound(w, r.Method, reqPath)
		return
	}
	var payload streamTokenPayload
	if json.Unmarshal(raw, &payload) != nil || payload.Database == "" || payload.Table == "" || payload.RowID == "" || payload.Field == "" {
		writeNotFound(w, r.Method, reqPath)
		return
	}
	if payload.Exp > 0 && time.Now().Unix() > payload.Exp {
		writeNotFound(w, r.Method, reqPath)
		return
	}
	if !h.validStreamingCookie(r) {
		if payload.SessionHash != "" && h.deps.Sessions != nil && !h.deps.Sessions.HasDataAPIHash(payload.SessionHash) {
			body := []byte(unauthorizedBody)
			hdr := w.Header()
			hdr.Set("Content-Type", "text/html; charset=utf-8")
			hdr.Set("Content-Length", strconv.Itoa(len(body)))
			w.WriteHeader(http.StatusUnauthorized)
			if r.Method != http.MethodHead {
				_, _ = w.Write(body)
			}
			return
		}
		body := []byte(redirectBody)
		hdr := w.Header()
		hdr.Set("Content-Type", "text/html")
		hdr.Set("Location", reqPath+"?RCType=EmbeddedRCFileProcessor&Redirect")
		// X-FMS-Session-Key is a stateless signed redirect-challenge cookie
		// carrying no session credentials; emit only HttpOnly to match
		// FileMaker Server Data API wire conformance while keeping expiry,
		// HMAC verification, post-logout SessionHash checks, and download
		// hardening intact.
		cookieAttr := streamingCookie + "=" + h.issueStreamingCookie() + "; HttpOnly"
		hdr.Set("Set-Cookie", cookieAttr)
		hdr.Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusFound)
		if r.Method != http.MethodHead {
			_, _ = w.Write(body)
		}
		return
	}

	var dataBytes []byte
	mimeType := ""
	if payload.SessionGlobal {
		if b, mt, found := h.sessionGlobalContainer(payload); found {
			dataBytes, mimeType = b, mt
		}
	}
	ctx := r.Context()
	if dataBytes == nil {
		driver, err := h.deps.Databases.DriverFor(ctx, payload.Database)
		if err != nil {
			writeNotFound(w, r.Method, reqPath)
			return
		}
		svc := data.NewService(driver)
		row, err := svc.GetRow(ctx, payload.Table, payload.RowID)
		if err != nil {
			writeNotFound(w, r.Method, reqPath)
			return
		}
		_ = svc.AttachContainerMeta(ctx, payload.Table, []map[string]interface{}{row})
		b64, _ := row[payload.Field].(string)
		if b64 == "" {
			writeNotFound(w, r.Method, reqPath)
			return
		}
		decoded, err := base64.StdEncoding.DecodeString(b64)
		if err != nil || len(decoded) == 0 {
			writeNotFound(w, r.Method, reqPath)
			return
		}
		dataBytes = decoded
		if meta, ok := row[containermeta.Key].(map[string]containermeta.Entry); ok {
			if e, ok := meta[payload.Field]; ok {
				mimeType = e.MimeType
			}
		}
		if mimeType == "" {
			if meta, err := containermeta.Load(ctx, driver.DB(), driver.Dialect(), payload.Table, []string{payload.RowID}); err == nil {
				if e, ok := meta[payload.RowID][payload.Field]; ok {
					mimeType = e.MimeType
				}
			}
		}
	}
	if mimeType == "" {
		mimeType = http.DetectContentType(dataBytes)
	}
	hdr := w.Header()
	hdr.Set("Content-Type", mimeType)
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	if isActiveContainerMime(mimeType) {
		hdr.Set("Content-Disposition", "attachment")
	}
	hdr.Set("Cache-Control", "max-age=8640001")
	hdr.Set("Content-Length", strconv.Itoa(len(dataBytes)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(dataBytes)
	}
}

func isActiveContainerMime(mimeType string) bool {
	base := strings.ToLower(strings.TrimSpace(strings.Split(mimeType, ";")[0]))
	switch base {
	case "text/html", "application/xhtml+xml", "image/svg+xml",
		"text/javascript", "application/javascript", "text/xml", "application/xml":
		return true
	default:
		return false
	}
}

func (h *Handler) sessionGlobalContainer(payload streamTokenPayload) ([]byte, string, bool) {
	if h == nil || payload.SessionHash == "" {
		return nil, "", false
	}
	colName, rep, ok := repetition.Split(payload.Field)
	if !ok {
		colName = payload.Field
		rep = 1
	}
	k := globalKey{
		table: strings.ToLower(payload.Table),
		col:   strings.ToLower(colName),
		rep:   rep,
	}
	h.globalsMu.RLock()
	defer h.globalsMu.RUnlock()
	sessGlobals := h.globals[payload.SessionHash]
	if sessGlobals == nil {
		return nil, "", false
	}
	val, exists := sessGlobals[k]
	if !exists || val.containerBytes == nil {
		return nil, "", false
	}
	mt := ""
	if val.containerMeta != nil {
		mt = val.containerMeta.MimeType
	}
	return val.containerBytes, mt, true
}
