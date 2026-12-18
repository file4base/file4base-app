package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/file4base/file4base-app/server/internal/clientip"
	"github.com/go-chi/chi/v5"
)

// DiscoveryConfig configures the unauthenticated /.well-known/file4base.json
// discovery endpoint.
type DiscoveryConfig struct {
	PublicURL  string
	ServerName string
	Version    string
	IPResolver *clientip.Resolver
}

// DiscoveryHandler serves /.well-known/file4base.json so clients given a
// domain name can discover the canonical File4Base API URL without hardcoding
// hosts or ports.
type DiscoveryHandler struct {
	publicURL  string
	serverName string
	version    string
	ipResolver *clientip.Resolver
}

type discoveryDocument struct {
	SchemaVersion int    `json:"schema_version"`
	Service       string `json:"service"`
	Server        string `json:"server"`
	Version       string `json:"version,omitempty"`
	Name          string `json:"name,omitempty"`
}

// ParsePublicURL validates and normalizes FILE4BASE_PUBLIC_URL. An empty input
// returns "", nil (meaning the server URL is derived from each request).
func ParsePublicURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	trimmed = strings.TrimRight(trimmed, "/")
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid public URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("public URL scheme must be http or https, got %q", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("public URL must include a host")
	}
	if u.User != nil {
		return "", fmt.Errorf("public URL must not include userinfo")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("public URL must not include query parameters or fragments")
	}
	u.Scheme = scheme
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String(), nil
}

// NewDiscoveryHandler creates a DiscoveryHandler from the given configuration.
func NewDiscoveryHandler(cfg DiscoveryConfig) *DiscoveryHandler {
	return &DiscoveryHandler{
		publicURL:  strings.TrimRight(strings.TrimSpace(cfg.PublicURL), "/"),
		serverName: strings.TrimSpace(cfg.ServerName),
		version:    strings.TrimSpace(cfg.Version),
		ipResolver: cfg.IPResolver,
	}
}

// RegisterRoutes mounts the server discovery manifest route on r.
func (h *DiscoveryHandler) RegisterRoutes(r chi.Router) {
	r.Get("/.well-known/file4base.json", h.Document)
}

// Document responds with the File4Base server discovery manifest.
func (h *DiscoveryHandler) Document(w http.ResponseWriter, r *http.Request) {
	serverURL := h.resolveServerURL(r)
	if serverURL == "" {
		http.Error(w, "unable to determine server URL", http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(discoveryDocument{
		SchemaVersion: 1,
		Service:       "file4base-api",
		Server:        serverURL,
		Version:       h.version,
		Name:          h.serverName,
	})
}

func (h *DiscoveryHandler) resolveServerURL(r *http.Request) string {
	if h.publicURL != "" {
		return h.publicURL
	}
	host := strings.TrimSpace(r.Host)
	if host == "" || !isSafeHostHeader(host) {
		return ""
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if h.ipResolver != nil && h.ipResolver.IsTrustedRequest(r) {
		proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
		if idx := strings.IndexByte(proto, ','); idx >= 0 {
			proto = strings.TrimSpace(proto[:idx])
		}
		switch strings.ToLower(proto) {
		case "http":
			scheme = "http"
		case "https":
			scheme = "https"
		}
	}
	return scheme + "://" + host
}

func isSafeHostHeader(host string) bool {
	for i := 0; i < len(host); i++ {
		c := host[i]
		if c <= ' ' || c == '/' || c == '\\' || c == '@' || c == '?' || c == '#' {
			return false
		}
	}
	return true
}
