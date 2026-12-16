package api_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync"
	"testing"

	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/fmdapi"
	"github.com/stretchr/testify/require"
)

func TestDataAPIRecordLockingDuringUpload(t *testing.T) {
	store, err := control.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	h := newAPIHarness(t, api.Options{
		AllowPublicDatabaseCreation: true,
		ControlStore:                store,
		DataAPI: &fmdapi.Config{Databases: []fmdapi.DatabaseAlias{
			{Name: dataAPIDatabase, Database: dataAPIDatabase},
		}},
	})

	_, exists, err := h.mgr.LookupDatabase(t.Context(), dataAPIDatabase)
	require.NoError(t, err)
	if exists {
		_ = h.mgr.DropDatabase(context.Background(), dataAPIDatabase)
	}
	created := false
	t.Cleanup(func() {
		if created {
			_ = h.mgr.DropDatabase(context.Background(), dataAPIDatabase)
		}
	})
	require.NoError(t, migrateDataAPIReference(t, h, &created))

	login := func(user string) string {
		req := httptest.NewRequest(http.MethodPost, "/fmi/data/vLatest/databases/"+dataAPIDatabase+"/sessions", strings.NewReader("{}"))
		req.Host = dataAPIReplayHost
		req.TLS = &tls.ConnectionState{ServerName: dataAPIReplayHost}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", dataAPIBasic(user))
		rec := httptest.NewRecorder()
		h.router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		var resp struct {
			Response struct {
				Token string `json:"token"`
			} `json:"response"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.NotEmpty(t, resp.Response.Token)
		return resp.Response.Token
	}

	tokA := login("api_rw")
	tokB := login("admin")

	// Start a multipart upload and pause mid-part once uploadContainer enters the
	// multipart read loop (after acquiring the per-record lock).
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	partStarted := make(chan struct{})
	releaseUpload := make(chan struct{})
	uploadDone := make(chan *httptest.ResponseRecorder, 1)

	go func() {
		hdr := textproto.MIMEHeader{}
		hdr.Set("Content-Disposition", `form-data; name="upload"; filename="lock.txt"`)
		hdr.Set("Content-Type", "text/plain")
		part, perr := mw.CreatePart(hdr)
		if perr == nil {
			_, _ = io.WriteString(part, "holding-")
			close(partStarted)
			<-releaseUpload
			_, _ = io.WriteString(part, "record-lock")
		}
		_ = pw.CloseWithError(mw.Close())
	}()

	go func() {
		req := httptest.NewRequest(http.MethodPost, "/fmi/data/vLatest/databases/"+dataAPIDatabase+"/layouts/API_Customers/records/5/containers/Photo", pr)
		req.Host = dataAPIReplayHost
		req.TLS = &tls.ConnectionState{ServerName: dataAPIReplayHost}
		req.Header.Set("Authorization", "Bearer "+tokA)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		h.router.ServeHTTP(rec, req)
		uploadDone <- rec
	}()

	<-partStarted

	assertLocked301 := func(method, path, body string, headers map[string]string) {
		t.Helper()
		var bodyReader io.Reader
		if body != "" {
			bodyReader = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, path, bodyReader)
		req.Host = dataAPIReplayHost
		req.TLS = &tls.ConnectionState{ServerName: dataAPIReplayHost}
		req.Header.Set("Authorization", "Bearer "+tokB)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.JSONEq(t, `{"messages":[{"code":"301","message":"Record is in use by another user"}],"response":{}}`, rec.Body.String())
	}

	// Concurrent edit, delete, duplicate, and container upload on record 5 must all return 301.
	assertLocked301(http.MethodPatch, "/fmi/data/vLatest/databases/"+dataAPIDatabase+"/layouts/API_Customers/records/5",
		`{"fieldData":{"Notes":"blocked"}}`, map[string]string{"Content-Type": "application/json"})
	assertLocked301(http.MethodDelete, "/fmi/data/vLatest/databases/"+dataAPIDatabase+"/layouts/API_Customers/records/5",
		"", nil)
	assertLocked301(http.MethodPost, "/fmi/data/vLatest/databases/"+dataAPIDatabase+"/layouts/API_Customers/records/5",
		`{}`, map[string]string{"Content-Type": "application/json"})

	var uploadCT string
	var uploadBuf strings.Builder
	umw := multipart.NewWriter(&uploadBuf)
	p, err := umw.CreateFormFile("upload", "other.txt")
	require.NoError(t, err)
	_, err = io.WriteString(p, "data")
	require.NoError(t, err)
	require.NoError(t, umw.Close())
	uploadCT = umw.FormDataContentType()
	assertLocked301(http.MethodPost, "/fmi/data/vLatest/databases/"+dataAPIDatabase+"/layouts/API_Customers/records/5/containers/Photo",
		uploadBuf.String(), map[string]string{"Content-Type": uploadCT})

	// Writing a different record concurrently must still succeed.
	otherReq := httptest.NewRequest(http.MethodPatch,
		"/fmi/data/vLatest/databases/"+dataAPIDatabase+"/layouts/API_Customers/records/6",
		strings.NewReader(`{"fieldData":{"Pin":"9999"}}`))
	otherReq.Host = dataAPIReplayHost
	otherReq.TLS = &tls.ConnectionState{ServerName: dataAPIReplayHost}
	otherReq.Header.Set("Authorization", "Bearer "+tokB)
	otherReq.Header.Set("Content-Type", "application/json")
	otherRec := httptest.NewRecorder()
	h.router.ServeHTTP(otherRec, otherReq)
	require.Equal(t, http.StatusOK, otherRec.Code, "otherRec body: %s", otherRec.Body.String())

	// Allow the upload to complete and verify the lock is released afterwards.
	var once sync.Once
	once.Do(func() { close(releaseUpload) })
	upRec := <-uploadDone
	require.Equal(t, http.StatusOK, upRec.Code)
	require.JSONEq(t, `{"response":{"modId":"1"},"messages":[{"code":"0","message":"OK"}]}`, upRec.Body.String())

	afterReq := httptest.NewRequest(http.MethodPatch,
		"/fmi/data/vLatest/databases/"+dataAPIDatabase+"/layouts/API_Customers/records/5",
		strings.NewReader(`{"fieldData":{"Pin":"8888"}}`))
	afterReq.Host = dataAPIReplayHost
	afterReq.TLS = &tls.ConnectionState{ServerName: dataAPIReplayHost}
	afterReq.Header.Set("Authorization", "Bearer "+tokB)
	afterReq.Header.Set("Content-Type", "application/json")
	afterRec := httptest.NewRecorder()
	h.router.ServeHTTP(afterRec, afterReq)
	require.Equal(t, http.StatusOK, afterRec.Code, "after-release body: %s", afterRec.Body.String())
}
