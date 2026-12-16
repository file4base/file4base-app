package api_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vmihailenco/msgpack/v5"

	"github.com/file4base/file4base-app/server/internal/api"
	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/testdb"
)

// backupFileOf reads a backup as its download gives it.
func backupFileOf(t *testing.T, s *serverToolsHarness, token, id string) map[string]json.RawMessage {
	t.Helper()
	raw := s.do(http.MethodGet, "/api/v1/server/backups/"+id+"/download", token, nil, nil)
	require.Equal(t, http.StatusOK, raw.Code)
	var file map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw.Body.Bytes(), &file))
	return file
}

func dataBundleOf(t *testing.T, file map[string]json.RawMessage) schema.DatabaseDataBundle {
	t.Helper()
	var b64 string
	require.NoError(t, json.Unmarshal(file["data_bundle_b64"], &b64))
	raw, err := base64.StdEncoding.DecodeString(b64)
	require.NoError(t, err)
	var bundle schema.DatabaseDataBundle
	require.NoError(t, msgpack.Unmarshal(raw, &bundle))
	return bundle
}

// A backup is the database at one moment: what users change while it is
// taken, between its design and its records, is not in it (#203).
func TestBackup_IsOneSnapshotWhileUsersWrite(t *testing.T) {
	s := newServerToolsHarness(t, false)
	ctx, svc, dataSvc, _, _ := backupFixture(t, s)
	defer api.SetBackupHookForTest(func() {
		_, err := dataSvc.InsertRow(ctx, "samples", map[string]interface{}{"note": "written during the backup"})
		require.NoError(t, err)
		_, err = svc.CreateTable(ctx, "later", "later")
		require.NoError(t, err)
	})()

	code, id := s.backup(s.aliceToken, nil)
	require.Equal(t, http.StatusCreated, code)
	file := backupFileOf(t, s, s.aliceToken, id)
	var tables map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(file["tables"], &tables))
	assert.Contains(t, tables, "samples")
	assert.NotContains(t, tables, "later", "a table created during the backup is not in it")
	bundle := dataBundleOf(t, file)
	assert.Len(t, bundle.TablesData["samples"], 1, "nor is a record written during it")
	assert.NotContains(t, bundle.TablesData, "later")

	rows, err := dataSvc.ListRows(ctx, "samples", data.QueryOptions{Limit: 100})
	require.NoError(t, err)
	assert.Len(t, rows, 2, "the write itself went through")
}

// On PostgreSQL a table changed in a way that rewrites it while a backup
// runs would read as empty in the backup: the change waits for it instead.
func TestBackup_TableRewritesWaitForIt(t *testing.T) {
	if testdb.Engine() != dbal.EnginePostgres {
		t.Skip("PostgreSQL only")
	}
	s := newServerToolsHarness(t, false)
	ctx, _, _, _, _ := backupFixture(t, s)
	live, err := s.mgr.DriverFor(ctx, s.aliceDB)
	require.NoError(t, err)
	var alterErr error
	defer api.SetBackupHookForTest(func() {
		conn, err := live.DB().Conn(ctx)
		require.NoError(t, err)
		defer conn.Close()
		_, err = conn.ExecContext(ctx, `SET lock_timeout = '300ms'`)
		require.NoError(t, err)
		_, alterErr = conn.ExecContext(ctx, `ALTER TABLE samples ADD COLUMN rewritten INT`)
	})()
	code, _ := s.backup(s.aliceToken, nil)
	require.Equal(t, http.StatusCreated, code)
	require.Error(t, alterErr, "the change waited for the backup")
	assert.Contains(t, alterErr.Error(), "lock timeout")
}

// The records of a backup are written as they are read, and are those the
// data export gives.
func TestBackup_StreamsTheRecordsTheExportGives(t *testing.T) {
	s := newServerToolsHarness(t, false)
	ctx, svc, dataSvc, _, _ := backupFixture(t, s)
	for i := 0; i < 300; i++ {
		_, err := dataSvc.InsertRow(ctx, "samples", map[string]interface{}{"note": fmt.Sprintf("record %d", i), "note[2]": "x"})
		require.NoError(t, err)
	}
	code, id := s.backup(s.aliceToken, nil)
	require.Equal(t, http.StatusCreated, code)
	streamed := dataBundleOf(t, backupFileOf(t, s, s.aliceToken, id))

	exported, err := svc.ExportDatabaseData(ctx, s.aliceDB)
	require.NoError(t, err)
	var buffered schema.DatabaseDataBundle
	require.NoError(t, msgpack.Unmarshal(exported, &buffered))
	assert.Equal(t, buffered.Format, streamed.Format)
	assert.Equal(t, buffered.DatabaseName, streamed.DatabaseName)
	assert.Len(t, streamed.TablesData["samples"], 301)
	assert.Equal(t, buffered.TablesData, streamed.TablesData)
}

// A restore that fails part-way leaves the database as it was: here its
// records cannot be put back after its tables and fields were (#203).
func TestRestore_FailingPartWayLeavesTheDatabaseUnchanged(t *testing.T) {
	s := newServerToolsHarness(t, false)
	ctx, svc, dataSvc, echo, id := backupFixture(t, s)
	code, backupID := s.backup(s.aliceToken, nil)
	require.Equal(t, http.StatusCreated, code)

	// Changed since the backup: a field and a table added, a record edited.
	_, err := svc.AddColumn(ctx, echo.TableID, schema.ColumnMetadata{
		Name: "extra", DisplayName: "extra", FieldType: dbal.FieldTypeText, IsNullable: true})
	require.NoError(t, err)
	later, err := svc.CreateTable(ctx, "later", "later")
	require.NoError(t, err)
	_, err = dataSvc.InsertRow(ctx, "later", map[string]interface{}{})
	require.NoError(t, err)
	_, err = dataSvc.UpdateRow(ctx, "samples", id, map[string]interface{}{"note": "edited", "extra": "kept"})
	require.NoError(t, err)

	// A backup whose records name a field its tables do not have.
	file := backupFileOf(t, s, s.aliceToken, backupID)
	bundle := dataBundleOf(t, file)
	bundle.TablesData["samples"][0]["ghost"] = "no such field"
	raw, err := msgpack.Marshal(bundle)
	require.NoError(t, err)
	file["data_bundle_b64"], _ = json.Marshal(base64.StdEncoding.EncodeToString(raw))
	damaged, err := json.Marshal(file)
	require.NoError(t, err)
	up := s.doRaw(http.MethodPost, "/api/v1/server/backups/upload", s.aliceToken, "application/json", damaged)
	require.Equal(t, http.StatusCreated, up.Code, up.Body.String())
	var uploaded struct{ ID string }
	require.NoError(t, json.Unmarshal(up.Body.Bytes(), &uploaded))

	rec := s.do(http.MethodPost, "/api/v1/server/backups/"+uploaded.ID+"/restore", s.aliceToken, nil, nil)
	require.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "ghost", "the error says what failed")
	assert.Contains(t, rec.Body.String(), "rolled back")

	tables, err := svc.ListTables(ctx)
	require.NoError(t, err)
	names := map[string]schema.TableMetadata{}
	for _, tb := range tables {
		names[tb.Name] = tb
	}
	require.Contains(t, names, "later", "the table added since is still there")
	hasExtra := false
	for _, c := range names["samples"].Columns {
		hasExtra = hasExtra || c.Name == "extra"
	}
	assert.True(t, hasExtra, "so is the field")
	got, err := dataSvc.GetRow(ctx, "samples", id)
	require.NoError(t, err)
	assert.Equal(t, "edited", got["note"], "and the record as it was edited")
	assert.Equal(t, "kept", got["extra"])
	laterRows, err := dataSvc.ListRows(ctx, later.Name, data.QueryOptions{Limit: 10})
	require.NoError(t, err)
	assert.Len(t, laterRows, 1)

	var list backupList
	s.do(http.MethodGet, "/api/v1/server/backups", s.aliceToken, nil, &list)
	assert.Len(t, list.Backups, 2, "no pre-restore backup is left: nothing was changed")
}

// A field validated as unique is restored.
func TestRestore_KeepsAUniqueField(t *testing.T) {
	s := newServerToolsHarness(t, false)
	ctx, svc, dataSvc, echo, id := backupFixture(t, s)
	rules := `{"unique":true}`
	_, err := svc.AddColumn(ctx, echo.TableID, schema.ColumnMetadata{
		Name: "code", DisplayName: "code", FieldType: dbal.FieldTypeText, IsNullable: true, ValidationRules: &rules})
	require.NoError(t, err)
	_, err = dataSvc.UpdateRow(ctx, "samples", id, map[string]interface{}{"code": "A1"})
	require.NoError(t, err)
	code, backupID := s.backup(s.aliceToken, nil)
	require.Equal(t, http.StatusCreated, code)
	_, err = dataSvc.UpdateRow(ctx, "samples", id, map[string]interface{}{"code": "B2"})
	require.NoError(t, err)

	rec := s.do(http.MethodPost, "/api/v1/server/backups/"+backupID+"/restore", s.aliceToken, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got, err := dataSvc.GetRow(ctx, "samples", id)
	require.NoError(t, err)
	assert.Equal(t, "A1", got["code"])
	_, err = dataSvc.InsertRow(ctx, "samples", map[string]interface{}{"code": "A1"})
	assert.Error(t, err, "the field is still unique")
}

// A restore goes into the database the backup was authorized for, whatever
// else its file says: a key "Database" next to "database", which a JSON
// decoder reads as it, does not choose the database.
func TestRestore_IntoTheAuthorizedDatabaseOnly(t *testing.T) {
	s := newServerToolsHarness(t, false)
	backupFixture(t, s)
	code, backupID := s.backup(s.aliceToken, nil)
	require.Equal(t, http.StatusCreated, code)
	file := backupFileOf(t, s, s.aliceToken, backupID)
	file["Database"], _ = json.Marshal(s.bobDB)
	file["DATABASE"], _ = json.Marshal(s.bobDB)
	forged, err := json.Marshal(file)
	require.NoError(t, err)
	up := s.doRaw(http.MethodPost, "/api/v1/server/backups/upload", s.aliceToken, "application/json", forged)
	require.Equal(t, http.StatusCreated, up.Code, up.Body.String())
	var uploaded struct{ ID string }
	require.NoError(t, json.Unmarshal(up.Body.Bytes(), &uploaded))

	bobDriver, err := s.mgr.DriverFor(context.Background(), s.bobDB)
	require.NoError(t, err)
	before, err := schema.NewService(bobDriver).ListTables(context.Background())
	require.NoError(t, err)

	var res struct {
		Database string `json:"database"`
	}
	rec := s.do(http.MethodPost, "/api/v1/server/backups/"+uploaded.ID+"/restore", s.aliceToken, nil, &res)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, s.aliceDB, res.Database)
	after, err := schema.NewService(bobDriver).ListTables(context.Background())
	require.NoError(t, err)
	assert.Equal(t, len(before), len(after), "Bob's database was not touched")
}

// A restore that completes keeps a pre-restore backup, which undoes it.
func TestRestore_KeepsAPreRestoreBackup(t *testing.T) {
	s := newServerToolsHarness(t, false)
	ctx, _, dataSvc, _, id := backupFixture(t, s)
	code, backupID := s.backup(s.aliceToken, nil)
	require.Equal(t, http.StatusCreated, code)
	_, err := dataSvc.UpdateRow(ctx, "samples", id, map[string]interface{}{"note": "edited"})
	require.NoError(t, err)

	var res struct {
		Status           string `json:"status"`
		PreRestoreBackup string `json:"pre_restore_backup"`
	}
	rec := s.do(http.MethodPost, "/api/v1/server/backups/"+backupID+"/restore", s.aliceToken, nil, &res)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "restored", res.Status)
	require.NotEmpty(t, res.PreRestoreBackup)
	got, err := dataSvc.GetRow(ctx, "samples", id)
	require.NoError(t, err)
	assert.Equal(t, "a", got["note"])

	var list struct {
		Backups []struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"backups"`
	}
	s.do(http.MethodGet, "/api/v1/server/backups", s.aliceToken, nil, &list)
	types := map[string]string{}
	for _, b := range list.Backups {
		types[b.ID] = b.Type
	}
	assert.Equal(t, "pre_restore", types[res.PreRestoreBackup])

	rec = s.do(http.MethodPost, "/api/v1/server/backups/"+res.PreRestoreBackup+"/restore", s.aliceToken, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got, err = dataSvc.GetRow(ctx, "samples", id)
	require.NoError(t, err)
	assert.Equal(t, "edited", got["note"], "the pre-restore backup undid the restore")
}

// A backup written before #203, its fields in alphabetical order, is still
// listed and restored; an interrupted one is not listed.
func TestBackup_OlderFilesAreStillRead(t *testing.T) {
	s := newServerToolsHarness(t, true)
	ctx, _, dataSvc, _, id := backupFixture(t, s)
	code, backupID := s.backup(s.aliceToken, nil)
	require.Equal(t, http.StatusCreated, code)
	file := backupFileOf(t, s, s.aliceToken, backupID)

	var dir struct {
		BackupsDir string `json:"backups_dir"`
	}
	s.do(http.MethodGet, "/api/v1/server/backups", s.adminToken, nil, &dir)
	require.NotEmpty(t, dir.BackupsDir)
	file["id"], _ = json.Marshal("bkp_legacy")
	file["notes"], _ = json.Marshal("written by 0.22")
	legacy, err := json.MarshalIndent(file, "", "  ") // keys sorted, as 0.22 wrote them
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir.BackupsDir, "bkp_legacy.f4b.json"), legacy, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir.BackupsDir, "bkp_cut.f4b.json.partial"), legacy[:100], 0o600))

	var list struct {
		Backups []struct {
			ID       string `json:"id"`
			Database string `json:"database"`
			Notes    string `json:"notes"`
		} `json:"backups"`
	}
	s.do(http.MethodGet, "/api/v1/server/backups", s.aliceToken, nil, &list)
	ids := map[string]string{}
	for _, b := range list.Backups {
		ids[b.ID] = b.Notes
		assert.Equal(t, s.aliceDB, b.Database)
	}
	assert.Equal(t, "written by 0.22", ids["bkp_legacy"])
	assert.NotContains(t, ids, "bkp_cut")

	_, err = dataSvc.UpdateRow(ctx, "samples", id, map[string]interface{}{"note": "edited"})
	require.NoError(t, err)
	rec := s.do(http.MethodPost, "/api/v1/server/backups/bkp_legacy/restore", s.aliceToken, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got, err := dataSvc.GetRow(context.Background(), "samples", id)
	require.NoError(t, err)
	assert.Equal(t, "a", got["note"])
}

// A restore does not start while a backup of the database is being taken.
func TestRestore_WaitsForNoBackupOfTheDatabase(t *testing.T) {
	s := newServerToolsHarness(t, false)
	backupFixture(t, s)
	code, id := s.backup(s.aliceToken, nil)
	require.Equal(t, http.StatusCreated, code)

	entered, release := make(chan struct{}), make(chan struct{})
	defer api.SetBackupHookForTest(func() {
		entered <- struct{}{}
		<-release
	})()
	done := make(chan int, 1)
	go func() {
		rec := s.doRaw(http.MethodPost, "/api/v1/server/backups", s.aliceToken, "application/json", []byte(`{}`))
		done <- rec.Code
	}()
	<-entered
	rec := s.do(http.MethodPost, "/api/v1/server/backups/"+id+"/restore", s.aliceToken, nil, nil)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	close(release)
	assert.Equal(t, http.StatusCreated, <-done)
	api.SetBackupHookForTest(nil)()

	rec = s.do(http.MethodPost, "/api/v1/server/backups/"+id+"/restore", s.aliceToken, nil, nil)
	assert.Equal(t, http.StatusOK, rec.Code, "once the backup ends: %s", rec.Body.String())
}

func TestRestore_ClearsPostBackupScriptsValidationAndRestoresCalcFormula(t *testing.T) {
	s := newServerToolsHarness(t, false)
	ctx := context.Background()
	driver, err := s.mgr.DriverFor(ctx, s.aliceDB)
	require.NoError(t, err)
	svc := schema.NewService(driver)
	require.NoError(t, svc.EnsureSystemTables(ctx))

	tbl, err := svc.CreateTable(ctx, "Items", "items")
	require.NoError(t, err)
	titleCol, err := svc.AddColumn(ctx, tbl.ID, schema.ColumnMetadata{
		Name:        "title",
		DisplayName: "Title",
		FieldType:   dbal.FieldTypeText,
		IsNullable:  true,
	})
	require.NoError(t, err)
	origFormula := `1 + 1`
	calcCol, err := svc.AddColumn(ctx, tbl.ID, schema.ColumnMetadata{
		Name:               "total",
		DisplayName:        "Total",
		FieldType:          dbal.FieldTypeCalculation,
		IsNullable:         true,
		CalculationFormula: &origFormula,
	})
	require.NoError(t, err)

	// Take backup while there are 0 scripts, no validation rule on Title, and Total = 1 + 1.
	code, backupID := s.backup(s.aliceToken, nil)
	require.Equal(t, http.StatusCreated, code)

	// Make post-backup schema mutations: add a script, add validation rule, alter calc formula.
	_, err = svc.CreateScript(ctx, "PostBackupScript", tbl.Name, nil, true, nil)
	require.NoError(t, err)
	valRule := `{"not_empty":true}`
	_, err = svc.UpdateColumn(ctx, tbl.ID, titleCol.ID, schema.UpdateColumnOptions{
		DisplayName:      "Title",
		ValidationRules:  &valRule,
		UpdateValidation: true,
	})
	require.NoError(t, err)
	editedFormula := `2 + 2`
	_, err = svc.UpdateColumn(ctx, tbl.ID, calcCol.ID, schema.UpdateColumnOptions{
		DisplayName:        "Total",
		CalculationFormula: &editedFormula,
		UpdateCalculation:  true,
	})
	require.NoError(t, err)

	// Restore backup and verify all three mutations are rolled back.
	rec := s.do(http.MethodPost, "/api/v1/server/backups/"+backupID+"/restore", s.aliceToken, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	scripts, err := svc.ListScripts(ctx)
	require.NoError(t, err)
	assert.Empty(t, scripts, "post-backup script must be removed even when backup had zero scripts")

	tables, err := svc.ListTables(ctx)
	require.NoError(t, err)
	var restoredTitle, restoredCalc *schema.ColumnMetadata
	for _, tblMeta := range tables {
		if tblMeta.ID != tbl.ID {
			continue
		}
		for i := range tblMeta.Columns {
			col := &tblMeta.Columns[i]
			if col.ID == titleCol.ID {
				restoredTitle = col
			} else if col.ID == calcCol.ID {
				restoredCalc = col
			}
		}
	}
	require.NotNil(t, restoredTitle)
	assert.Nil(t, restoredTitle.ValidationRules, "post-backup validation rule must be cleared")
	require.NotNil(t, restoredCalc)
	require.NotNil(t, restoredCalc.CalculationFormula)
	assert.Equal(t, origFormula, *restoredCalc.CalculationFormula, "calculation formula must be restored")
}
