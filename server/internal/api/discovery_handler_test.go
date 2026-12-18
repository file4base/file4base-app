package api

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/file4base/file4base-app/server/internal/clientip"
	"github.com/go-chi/chi/v5"
)

func TestParsePublicURL(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "empty", input: "   ", want: ""},
		{name: "https normalized", input: "https://files.example.com/", want: "https://files.example.com"},
		{name: "http with port and subpath", input: "http://file4base.local:8080/f4b/", want: "http://file4base.local:8080/f4b"},
		{name: "uppercase scheme normalized", input: "HTTPS://FILES.EXAMPLE.COM", want: "https://FILES.EXAMPLE.COM"},
		{name: "rejects credentials", input: "https://user:pass@files.example.com", wantErr: true},
		{name: "rejects query", input: "https://files.example.com?a=1", wantErr: true},
		{name: "rejects fragment", input: "https://files.example.com#frag", wantErr: true},
		{name: "rejects ftp", input: "ftp://files.example.com", wantErr: true},
		{name: "rejects missing host", input: "https:///path", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParsePublicURL(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParsePublicURL(%q) = %q, want error", tc.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParsePublicURL(%q) unexpected error: %v", tc.input, err)
			}
			if got != tc.want {
				t.Fatalf("ParsePublicURL(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestDiscoveryHandler_ExplicitPublicURL(t *testing.T) {
	r := chi.NewRouter()
	h := NewDiscoveryHandler(DiscoveryConfig{
		PublicURL:  "https://files.example.com:8443",
		ServerName: "Acme Production",
		Version:    "0.24.0",
	})
	h.RegisterRoutes(r)

	req := httptest.NewRequest(http.MethodGet, "/.well-known/file4base.json", nil)
	req.Host = "internal:8080"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=300" {
		t.Fatalf("Cache-Control = %q, want public, max-age=300", cc)
	}

	var doc discoveryDocument
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if doc.SchemaVersion != 1 || doc.Service != "file4base-api" || doc.Server != "https://files.example.com:8443" || doc.Name != "Acme Production" || doc.Version != "0.24.0" {
		t.Fatalf("unexpected document: %+v", doc)
	}
}

func TestDiscoveryHandler_RequestDerivedAndProxyTrust(t *testing.T) {
	trusted, err := clientip.ParseTrustedProxies("172.18.0.0/16")
	if err != nil {
		t.Fatalf("ParseTrustedProxies: %v", err)
	}
	ipResolver := clientip.NewResolver(trusted)

	r := chi.NewRouter()
	NewDiscoveryHandler(DiscoveryConfig{
		Version:    "0.24.0",
		IPResolver: ipResolver,
	}).RegisterRoutes(r)

	t.Run("untrusted peer ignores X-Forwarded-Proto", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/.well-known/file4base.json", nil)
		req.Host = "file4base.local:8080"
		req.RemoteAddr = "203.0.113.10:50000"
		req.Header.Set("X-Forwarded-Proto", "https")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var doc discoveryDocument
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if doc.Server != "http://file4base.local:8080" {
			t.Fatalf("server = %q, want http://file4base.local:8080", doc.Server)
		}
	})

	t.Run("trusted proxy honours X-Forwarded-Proto", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/.well-known/file4base.json", nil)
		req.Host = "files.example.com"
		req.RemoteAddr = "172.18.0.5:41234"
		req.Header.Set("X-Forwarded-Proto", "https, http")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var doc discoveryDocument
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if doc.Server != "https://files.example.com" {
			t.Fatalf("server = %q, want https://files.example.com", doc.Server)
		}
	})

	t.Run("direct TLS request uses https", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/.well-known/file4base.json", nil)
		req.Host = "file4base.local:3443"
		req.TLS = &tls.ConnectionState{}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var doc discoveryDocument
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if doc.Server != "https://file4base.local:3443" {
			t.Fatalf("server = %q, want https://file4base.local:3443", doc.Server)
		}
	})
}
