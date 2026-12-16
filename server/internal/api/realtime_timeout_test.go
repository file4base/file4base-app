package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/stretchr/testify/require"
)

func TestRequestTimeout_ExemptsNonPositiveRouteLimits(t *testing.T) {
	mw := api.RequestTimeout(25*time.Millisecond, map[string]time.Duration{
		"/api/v1/realtime": 0,
	})
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(60 * time.Millisecond):
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
			w.WriteHeader(http.StatusGatewayTimeout)
		}
	}))

	// Regular route hits the short 25ms timeout.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/data/orders", nil))
	require.Equal(t, http.StatusGatewayTimeout, rec.Code)

	// Exempted route (/api/v1/realtime with limit 0) survives past 25ms.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/realtime", nil))
	require.Equal(t, http.StatusOK, rec.Code)
}

func TestRealtimeWS_RejectsDisabledAccountStamp(t *testing.T) {
	h := newAPIHarness(t, api.Options{AllowPublicDatabaseCreation: true})
	db := uniqueDB("f4b_ws_stamp")
	h.createDatabase(db, "boss", "synthetic-test-password")
	ownerTok := h.login(db, "boss", "synthetic-test-password")

	rec := h.do(http.MethodPost, "/api/v1/security/users", ownerTok, map[string]interface{}{
		"username": "ws_user",
		"password": "synthetic-test-password",
		"role":     "user",
	}, nil)
	require.Equal(t, http.StatusCreated, rec.Code)
	userTok := h.login(db, "ws_user", "synthetic-test-password")

	var users []struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	}
	rec = h.do(http.MethodGet, "/api/v1/security/users", ownerTok, nil, &users)
	require.Equal(t, http.StatusOK, rec.Code)
	var wsUserID string
	for _, u := range users {
		if u.Username == "ws_user" {
			wsUserID = u.ID
		}
	}
	require.NotEmpty(t, wsUserID)

	// Disable ws_user; REST has not been called yet, so the token is still in
	// sessions.Store, but ServeWS must reject it on account stamp check (#300).
	rec = h.do(http.MethodPut, "/api/v1/security/users/"+wsUserID, ownerTok, map[string]interface{}{
		"is_active": false,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)

	srv := httptest.NewServer(h.router)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/realtime"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	require.NoError(t, err)
	defer conn.CloseNow()

	require.NoError(t, wsjson.Write(ctx, conn, map[string]string{"token": userTok}))
	var msg map[string]interface{}
	err = wsjson.Read(ctx, conn, &msg)
	require.Error(t, err)
	require.Equal(t, websocket.StatusPolicyViolation, websocket.CloseStatus(err))
}
