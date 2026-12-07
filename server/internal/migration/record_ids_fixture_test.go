package migration

import (
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testdata/recordids holds a file FileMaker Pro 26.0.2 filled with 90,000
// records, whose record IDs cross both token-length boundaries (16,511 and
// 82,047). See testdata/recordids/README.md.
const recordIDsFixtureDir = "testdata/recordids"

func readGzipTestdata(t *testing.T, path string) []byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Every Seq record keeps the record ID FileMaker gave it, which its serial
// SeqNo equals: the records were created one by one in a new table, so
// FileMaker numbered both from 1 to 90,000.
func TestNativeRecordIDsAcrossTokenLengths(t *testing.T) {
	req := MigrationRequest{
		DesignXML:      string(readGzipTestdata(t, filepath.Join(recordIDsFixtureDir, "F4B_RecordIDs.xml.gz"))),
		NativeFileName: "F4B_RecordIDs.fmp12",
	}
	converted, err := AnalyzeAndConvertNative(req, readGzipTestdata(t, filepath.Join(recordIDsFixtureDir, "F4B_RecordIDs.fmp12.gz")))
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]interface{}
	for name, r := range converted.TableRows {
		if strings.EqualFold(name, "seq") {
			rows = r
		}
	}
	if len(rows) != 90000 {
		t.Fatalf("Seq rows = %d, want 90000", len(rows))
	}
	seen := make(map[string]bool, len(rows))
	bad := 0
	for _, row := range rows {
		seq := fmt.Sprint(row["seqno"])
		identity, _ := row["__record_identity"].(map[string]interface{})
		id, ok := identity["record_id"]
		if !ok || fmt.Sprint(id) != seq {
			if bad++; bad <= 5 {
				t.Errorf("SeqNo %s: record ID %v (present %v)", seq, id, ok)
			}
			continue
		}
		seen[seq] = true
	}
	if bad > 5 {
		t.Errorf("%d records in all did not keep their record ID", bad)
	}
	for _, seq := range []string{"1", "127", "128", "16511", "16512", "82047", "82048", "90000"} {
		if !seen[seq] {
			t.Errorf("record ID %s not kept", seq)
		}
	}
}
