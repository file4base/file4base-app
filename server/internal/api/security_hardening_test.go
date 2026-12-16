package api_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/file4base/file4base-app/server/internal/auth"
	"github.com/file4base/file4base-app/server/internal/crypto"
	"github.com/file4base/file4base-app/server/internal/fmdapi"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/telemetry"
	"github.com/stretchr/testify/require"
)

func TestSecurity_ProtectedCryptoMiddlewareRunsAfterAuth(t *testing.T) {
	h := newAPIHarness(t, api.Options{AllowPublicDatabaseCreation: true})
	// Sending an oversized encrypted payload to a protected endpoint without a
	// session must fail authentication (401) before crypto.Middleware buffers
	// up to 512 MiB.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/schemas/tables", bytes.NewReader(bytes.Repeat([]byte("A"), 2<<20)))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set(crypto.HeaderEncrypted, crypto.CipherAES256GCM)
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
}

func TestSecurity_WriteInternalErrorSanitizesClientDetail(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/data/orders", nil)
	telemetry.WriteInternalError(rec, req, io.ErrUnexpectedEOF)
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.NotContains(t, rec.Body.String(), "unexpected EOF")
	require.Contains(t, rec.Body.String(), "unexpected server error")
}

func TestSecurity_GuardSuperOwnerOnPrivilegesAndPermissions(t *testing.T) {
	db := uniqueDB("f4b_so_guard")
	h := newAPIHarness(t, api.Options{
		AllowPublicDatabaseCreation: true,
		SuperOwnerSeed:              []string{db + ":superboss"},
	})
	h.createDatabase(db, "superboss", "synthetic-test-password")
	superToken := h.login(db, "superboss", "synthetic-test-password")

	// Create a regular owner and an admin; neither is a super-owner.
	rec := h.do(http.MethodPost, "/api/v1/security/users", superToken, map[string]interface{}{
		"username": "co_owner",
		"password": "synthetic-test-password",
		"role":     "owner",
	}, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	rec = h.do(http.MethodPost, "/api/v1/security/users", superToken, map[string]interface{}{
		"username": "sub_admin",
		"password": "synthetic-test-password",
		"role":     "admin",
	}, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var users []struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	}
	rec = h.do(http.MethodGet, "/api/v1/security/users", superToken, nil, &users)
	require.Equal(t, http.StatusOK, rec.Code)
	var superID, ownerID string
	for _, u := range users {
		switch u.Username {
		case "superboss":
			superID = u.ID
		case "co_owner":
			ownerID = u.ID
		}
	}
	require.NotEmpty(t, superID)
	require.NotEmpty(t, ownerID)

	coOwnerToken := h.login(db, "co_owner", "synthetic-test-password")
	adminToken := h.login(db, "sub_admin", "synthetic-test-password")

	// Non-super-owner cannot change super-owner privilege set or permissions.
	rec = h.do(http.MethodPut, "/api/v1/security/users/"+superID+"/privilege-set", coOwnerToken, map[string]string{
		"privilege_set_id": "read_only_access",
	}, nil)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	rec = h.do(http.MethodPut, "/api/v1/security/users/"+superID+"/permissions", coOwnerToken, map[string]interface{}{
		"permissions": []interface{}{},
	}, nil)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	rec = h.do(http.MethodPut, "/api/v1/security/users/"+superID+"/table-permissions", coOwnerToken, map[string]interface{}{
		"permissions": []interface{}{},
	}, nil)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	// Admin cannot modify an owner's permissions.
	rec = h.do(http.MethodPut, "/api/v1/security/users/"+ownerID+"/permissions", adminToken, map[string]interface{}{
		"permissions": []interface{}{},
	}, nil)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

func TestSecurity_DataAPILayoutResponsePortalAccessAndAliasedStreaming(t *testing.T) {
	db := uniqueDB("f4b_dapi_sec")
	const alias = "Client Alias"
	h := newAPIHarness(t, api.Options{
		AllowPublicDatabaseCreation: true,
		DataAPI: &fmdapi.Config{
			Databases: []fmdapi.DatabaseAlias{{Name: alias, Database: db}},
		},
	})
	h.createDatabase(db, "boss", "synthetic-test-password")
	ownerTok := h.login(db, "boss", "synthetic-test-password")

	// Migrate two related tables ("Public", "Secrets") and a layout for each,
	// plus a portal on Public showing Secrets, and a restricted privilege set.
	design := `<FMPReport type="Report" version="21.0v1"><File name="Test.fmp12">
<BaseTableCatalog>
  <BaseTable id="1" name="Public"><FieldCatalog>
    <Field id="1" name="Title" dataType="Text"/>
    <Field id="2" name="Doc" dataType="Container"/>
  </FieldCatalog></BaseTable>
  <BaseTable id="2" name="Secrets"><FieldCatalog>
    <Field id="1" name="ParentTitle" dataType="Text"/>
    <Field id="2" name="SecretCode" dataType="Text"/>
  </FieldCatalog></BaseTable>
</BaseTableCatalog>
<RelationshipCatalog>
  <TableList>
    <Table id="1" name="Public" baseTableId="1" baseTable="Public"/>
    <Table id="2" name="Secrets" baseTableId="2" baseTable="Secrets"/>
  </TableList>
  <Relationship id="1">
    <LeftTable name="Public"/><RightTable name="Secrets"/>
    <JoinPredicateList><JoinPredicate type="Equal">
      <LeftField><Field table="Public" name="Title"/></LeftField>
      <RightField><Field table="Secrets" name="ParentTitle"/></RightField>
    </JoinPredicate></JoinPredicateList>
  </Relationship>
</RelationshipCatalog>
<LayoutCatalog>
  <Layout id="1" name="PublicAPI"><Table name="Public"/>
    <Object type="Field" bounds="10 10 100 20"><FieldObj><Name>Public::Title</Name></FieldObj></Object>
    <Object type="Field" bounds="10 40 100 20"><FieldObj><Name>Public::Doc</Name></FieldObj></Object>
    <Object type="Portal" bounds="10 70 300 100"><PortalObj><PortalTable name="Secrets"/></PortalObj>
      <Object type="Field" bounds="10 70 100 20"><FieldObj><Name>Secrets::SecretCode</Name></FieldObj></Object>
    </Object>
  </Layout>
  <Layout id="2" name="SecretAPI"><Table name="Secrets"/>
    <Object type="Field" bounds="10 10 100 20"><FieldObj><Name>Secrets::SecretCode</Name></FieldObj></Object>
  </Layout>
</LayoutCatalog>
</File></FMPReport>`
	rec := h.do(http.MethodPost, "/api/v1/solutions/migrate/apply", ownerTok, map[string]interface{}{
		"design_xml": design,
	}, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// Insert an HTML payload into Public.Doc and a secret row in Secrets.
	htmlPayload := "<html><body><script>alert(1)</script></body></html>"
	rec = h.do(http.MethodPost, "/api/v1/data/public/", ownerTok, map[string]interface{}{
		"title": "hello",
		"doc":   base64.StdEncoding.EncodeToString([]byte(htmlPayload)),
		"__container_meta": map[string]interface{}{
			"doc": map[string]interface{}{
				"filename":  "evil.html",
				"mime_type": "text/html",
			},
		},
	}, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	rec = h.do(http.MethodPost, "/api/v1/data/secrets/", ownerTok, map[string]interface{}{
		"parenttitle": "hello",
		"secretcode":  "TOP-SECRET-123",
	}, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var schemaTables []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	rec = h.do(http.MethodGet, "/api/v1/schemas/tables", ownerTok, nil, &schemaTables)
	require.Equal(t, http.StatusOK, rec.Code)
	tableIDs := map[string]string{}
	for _, st := range schemaTables {
		tableIDs[st.Name] = st.ID
	}
	var schemaLayouts []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	rec = h.do(http.MethodGet, "/api/v1/schemas/layouts", ownerTok, nil, &schemaLayouts)
	require.Equal(t, http.StatusOK, rec.Code)
	layoutIDs := map[string]string{}
	for _, sl := range schemaLayouts {
		layoutIDs[sl.Name] = sl.ID
	}

	// Ensure PublicAPI explicitly holds Title, Doc, and the Secrets portal.
	rec = h.do(http.MethodPut, "/api/v1/schemas/layouts/"+layoutIDs["PublicAPI"], ownerTok, map[string]interface{}{
		"name": "PublicAPI",
		"definition": map[string]interface{}{
			"table_occurrence": "Public",
			"objects": []map[string]interface{}{
				{"id": "f1", "type": "field", "x": 10, "y": 10, "width": 100, "height": 24, "field_binding": map[string]interface{}{"field_name": "title"}},
				{"id": "f2", "type": "field", "x": 10, "y": 40, "width": 100, "height": 24, "field_binding": map[string]interface{}{"field_name": "doc"}},
				{"id": "p1", "type": "portal", "name": "Secrets", "x": 10, "y": 80, "width": 300, "height": 120, "portal_config": map[string]interface{}{"occurrence": "Secrets"}},
				{"id": "pf1", "type": "field", "x": 20, "y": 90, "width": 100, "height": 20, "portal": "p1", "field_binding": map[string]interface{}{"field_name": "secretcode", "table_occurrence": "Secrets"}},
			},
		},
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Create a restricted privilege set: Public=view, Secrets=none, both layouts view, fmrest=true.
	var createdSet struct {
		ID string `json:"id"`
	}
	rec = h.do(http.MethodPost, "/api/v1/security/privilege-sets", ownerTok, map[string]interface{}{
		"name":   "LimitedAPI",
		"fmrest": true,
	}, &createdSet)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	rec = h.do(http.MethodPut, "/api/v1/security/privilege-sets/"+createdSet.ID+"/tables", ownerTok, map[string]interface{}{
		"tables": []map[string]interface{}{
			{"table_id": tableIDs["public"], "view": "yes", "edit": "no", "create": false, "delete": "no", "fields_default": "view_only"},
			{"table_id": tableIDs["secrets"], "view": "no", "edit": "no", "create": false, "delete": "no", "fields_default": "no_access"},
		},
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = h.do(http.MethodPut, "/api/v1/security/privilege-sets/"+createdSet.ID+"/layouts", ownerTok, map[string]interface{}{
		"layouts": []map[string]interface{}{
			{"layout_id": layoutIDs["PublicAPI"], "layout": "view_only", "records": "view_only"},
			{"layout_id": layoutIDs["SecretAPI"], "layout": "view_only", "records": "view_only"},
		},
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var apiUser struct {
		ID string `json:"id"`
	}
	rec = h.do(http.MethodPost, "/api/v1/security/users", ownerTok, map[string]interface{}{
		"username": "api_limited",
		"password": "synthetic-test-password",
		"role":     auth.RoleUser,
	}, &apiUser)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	rec = h.do(http.MethodPut, "/api/v1/security/users/"+apiUser.ID+"/privilege-set", ownerTok, map[string]string{
		"privilege_set_id": createdSet.ID,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Log into Data API using the aliased database name.
	escapedAlias := url.PathEscape(alias)
	loginReq := httptest.NewRequest(http.MethodPost, "/fmi/data/vLatest/databases/"+escapedAlias+"/sessions", bytes.NewReader([]byte(`{}`)))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.SetBasicAuth("api_limited", "synthetic-test-password")
	loginRec := httptest.NewRecorder()
	h.router.ServeHTTP(loginRec, loginReq)
	require.Equal(t, http.StatusOK, loginRec.Code, loginRec.Body.String())
	var loginResp struct {
		Response struct {
			Token string `json:"token"`
		} `json:"response"`
	}
	require.NoError(t, json.Unmarshal(loginRec.Body.Bytes(), &loginResp))
	dapiTok := loginResp.Response.Token

	// 1. Passing layout.response=SecretAPI on PublicAPI must NOT disclose Secrets records.
	for _, path := range []string{
		"/fmi/data/vLatest/databases/" + escapedAlias + "/layouts/PublicAPI/records?layout.response=SecretAPI",
		"/fmi/data/vLatest/databases/" + escapedAlias + "/layouts/PublicAPI/records/1?layout.response=SecretAPI",
	} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer "+dapiTok)
		w := httptest.NewRecorder()
		h.router.ServeHTTP(w, r)
		require.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
		require.NotContains(t, w.Body.String(), "TOP-SECRET-123")
	}

	// 2. Reading PublicAPI must hide Secrets portal rows AND give a working streaming URL for the alias.
	r := httptest.NewRequest(http.MethodGet, "/fmi/data/vLatest/databases/"+escapedAlias+"/layouts/PublicAPI/records", nil)
	r.Header.Set("Authorization", "Bearer "+dapiTok)
	w := httptest.NewRecorder()
	h.router.ServeHTTP(w, r)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), "TOP-SECRET-123")

	var recResp struct {
		Response struct {
			Data []struct {
				FieldData struct {
					Doc string `json:"Doc"`
				} `json:"fieldData"`
			} `json:"data"`
		} `json:"response"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &recResp))
	require.Len(t, recResp.Response.Data, 1)
	streamURL := recResp.Response.Data[0].FieldData.Doc
	require.Contains(t, streamURL, "/Streaming/MainDB/", w.Body.String())

	// Follow the 302 cookie challenge against the live test server to verify
	// aliased streaming resolves and active HTML gets sandbox + attachment headers.
	srv := httptest.NewServer(h.router)
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	pathIdx := strings.Index(streamURL, "/Streaming/MainDB/")
	resp, err := client.Get(srv.URL + streamURL[pathIdx:])
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
	require.Equal(t, "sandbox; default-src 'none'", resp.Header.Get("Content-Security-Policy"))
	require.Equal(t, "attachment", resp.Header.Get("Content-Disposition"))
	gotBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, htmlPayload, string(gotBody))
}

func TestSecurity_NotificationWebhookSecretMasked(t *testing.T) {
	s := newServerToolsHarness(t, true)
	const secretVal = "whsec_super_sensitive_value"

	// Configure notification channels with a secret.
	rec := s.do(http.MethodPut, "/api/v1/server/notifications", s.adminToken, map[string]interface{}{
		"webhook_enabled": true,
		"webhook_url":     "https://hooks.example.test/alerts",
		"webhook_secret":  secretVal,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotContains(t, rec.Body.String(), secretVal)

	var resp api.NotificationConfig
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.True(t, resp.WebhookSecretConfigured)
	require.Empty(t, resp.WebhookSecret)

	// GET must also omit the plaintext secret.
	rec = s.do(http.MethodGet, "/api/v1/server/notifications", s.adminToken, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotContains(t, rec.Body.String(), secretVal)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.True(t, resp.WebhookSecretConfigured)
	require.Empty(t, resp.WebhookSecret)

	// Updating without resending webhook_secret must preserve it.
	rec = s.do(http.MethodPut, "/api/v1/server/notifications", s.adminToken, map[string]interface{}{
		"webhook_enabled": true,
		"webhook_url":     "https://hooks.example.test/updated",
		"webhook_secret":  "",
	}, &resp)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.True(t, resp.WebhookSecretConfigured)
	require.Empty(t, resp.WebhookSecret)
}

func TestSecurity_ListDatabasesRedactsAnonymousMetadata(t *testing.T) {
	h := newAPIHarness(t, api.Options{AllowPublicDatabaseCreation: true})
	db := uniqueDB("f4b_list_meta")
	rec := h.do(http.MethodPost, "/api/v1/databases", "", map[string]interface{}{
		"database":      db,
		"solution_name": "Public Demo",
		"user":          "owner1",
		"password":      "synthetic-test-password",
		"file_options":  map[string]interface{}{"secret_flag": "hidden"},
		"page_setup":    map[string]interface{}{"paper": "A4"},
	}, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// Unauthenticated GET must expose only database and name per project.
	var anonBody struct {
		Databases []string                 `json:"databases"`
		Projects  []map[string]interface{} `json:"projects"`
		Active    string                   `json:"active"`
	}
	rec = h.do(http.MethodGet, "/api/v1/databases", "", nil, &anonBody)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, anonBody.Databases, db)
	var foundAnon map[string]interface{}
	for _, p := range anonBody.Projects {
		if p["database"] == db {
			foundAnon = p
			break
		}
	}
	require.NotNil(t, foundAnon)
	require.Equal(t, "Public Demo", foundAnon["name"])
	for _, hiddenKey := range []string{"engine", "design_locked", "file_options", "page_setup", "updated_at"} {
		_, present := foundAnon[hiddenKey]
		require.False(t, present, "anonymous response leaked %s", hiddenKey)
	}

	// Authenticated GET still receives full project metadata.
	tok := h.login(db, "owner1", "synthetic-test-password")
	var authBody struct {
		Projects []map[string]interface{} `json:"projects"`
		Active   string                   `json:"active"`
	}
	rec = h.do(http.MethodGet, "/api/v1/databases", tok, nil, &authBody)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, db, authBody.Active)
	var foundAuth map[string]interface{}
	for _, p := range authBody.Projects {
		if p["database"] == db {
			foundAuth = p
			break
		}
	}
	require.NotNil(t, foundAuth)
	_, hasEngine := foundAuth["engine"]
	_, hasDesignLocked := foundAuth["design_locked"]
	require.True(t, hasEngine)
	require.True(t, hasDesignLocked)
}

func TestSecurity_MFAReplayAndSelfChangeGuards(t *testing.T) {
	// Keep all {-30s, 0, +30s} steps within the server's ±1 drift window.
	if rem := time.Now().UTC().Unix() % 30; rem >= 27 {
		time.Sleep(time.Duration(30-rem)*time.Second + 50*time.Millisecond)
	}
	baseNow := time.Now().UTC()

	h := newAPIHarness(t, api.Options{AllowPublicDatabaseCreation: true})
	db := uniqueDB("f4b_mfa_guard")
	const ownerPw = "owner-secret-pw-1"
	const alicePw = "alice-secret-pw-1"
	h.createDatabase(db, "owner", ownerPw)
	ownerTok := h.login(db, "owner", ownerPw)

	var created struct {
		ID string `json:"id"`
	}
	rec := h.do(http.MethodPost, "/api/v1/security/users", ownerTok, map[string]string{
		"username": "alice",
		"password": alicePw,
		"role":     "user",
	}, &created)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	aliceTok := h.login(db, "alice", alicePw)

	// 1. Setup + enable MFA as self using step T-1.
	var setup1 schema.MFASetupInfo
	rec = h.do(http.MethodPost, "/api/v1/security/users/"+created.ID+"/mfa/setup", aliceTok, nil, &setup1)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	codePrev, err := schema.ComputeTOTPCode(setup1.Secret, baseNow.Add(-30*time.Second))
	require.NoError(t, err)
	rec = h.do(http.MethodPost, "/api/v1/security/users/"+created.ID+"/mfa/enable", aliceTok, map[string]string{
		"code":   codePrev,
		"secret": setup1.Secret,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// 2. Login using step T succeeds once, then replaying step T is rejected.
	codeCurr, err := schema.ComputeTOTPCode(setup1.Secret, baseNow)
	require.NoError(t, err)
	rec = h.do(http.MethodPost, "/api/v1/auth/login", "", map[string]string{
		"database": db, "username": "alice", "password": alicePw, "totp_code": codeCurr,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = h.do(http.MethodPost, "/api/v1/auth/login", "", map[string]string{
		"database": db, "username": "alice", "password": alicePw, "totp_code": codeCurr,
	}, nil)
	require.Equal(t, http.StatusUnauthorized, rec.Code, "TOTP code replay must be rejected")

	// 3. Re-enrolling MFA as self without current_password + current_code is refused (403).
	var setup2 schema.MFASetupInfo
	rec = h.do(http.MethodPost, "/api/v1/security/users/"+created.ID+"/mfa/setup", aliceTok, nil, &setup2)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	codeNew, err := schema.ComputeTOTPCode(setup2.Secret, baseNow)
	require.NoError(t, err)
	rec = h.do(http.MethodPost, "/api/v1/security/users/"+created.ID+"/mfa/enable", aliceTok, map[string]string{
		"code":   codeNew,
		"secret": setup2.Secret,
	}, nil)
	require.Equal(t, http.StatusForbidden, rec.Code, "self re-enroll without current password/TOTP must fail")

	// With current_password + step T+1 of setup1, self re-enroll succeeds.
	codeNext1, err := schema.ComputeTOTPCode(setup1.Secret, baseNow.Add(30*time.Second))
	require.NoError(t, err)
	rec = h.do(http.MethodPost, "/api/v1/security/users/"+created.ID+"/mfa/enable", aliceTok, map[string]string{
		"code":             codeNew,
		"secret":           setup2.Secret,
		"current_password": alicePw,
		"current_code":     codeNext1,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// 4. Self-disable without password/code or with wrong password is refused (403);
	// with valid current_password + fresh TOTP code on setup2 it succeeds.
	rec = h.do(http.MethodPost, "/api/v1/security/users/"+created.ID+"/mfa/disable", aliceTok, nil, nil)
	require.Equal(t, http.StatusForbidden, rec.Code)

	codeNext2, err := schema.ComputeTOTPCode(setup2.Secret, baseNow.Add(30*time.Second))
	require.NoError(t, err)
	rec = h.do(http.MethodPost, "/api/v1/security/users/"+created.ID+"/mfa/disable", aliceTok, map[string]string{
		"current_password": "wrong-password",
		"code":             codeNext2,
	}, nil)
	require.Equal(t, http.StatusForbidden, rec.Code)

	rec = h.do(http.MethodPost, "/api/v1/security/users/"+created.ID+"/mfa/disable", aliceTok, map[string]string{
		"current_password": alicePw,
		"code":             codeNext2,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// 5. Re-enable Alice's MFA, then confirm an owner can still disable another user's MFA with empty body.
	var setup3 schema.MFASetupInfo
	rec = h.do(http.MethodPost, "/api/v1/security/users/"+created.ID+"/mfa/setup", aliceTok, nil, &setup3)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	code3, err := schema.ComputeTOTPCode(setup3.Secret, baseNow)
	require.NoError(t, err)
	rec = h.do(http.MethodPost, "/api/v1/security/users/"+created.ID+"/mfa/enable", aliceTok, map[string]string{
		"code":   code3,
		"secret": setup3.Secret,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = h.do(http.MethodPost, "/api/v1/security/users/"+created.ID+"/mfa/disable", ownerTok, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}
