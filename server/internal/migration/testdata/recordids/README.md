# Record ID fixture

A database whose `Seq` table holds 90,000 records, made on 2026-12-07 with
FileMaker Server 26.0.2 and FileMaker Pro 26.0.2 (Windows, French system
settings). `record_ids_fixture_test.go` uses it to check that a native
migration keeps the record ID of every record, across both lengths of
FileMaker's record tokens (#282): one byte up to 127, two bytes up to 16,511,
three bytes from 16,512. It also covers 82,047 and 82,048, where the first byte
of the three-byte token changes (`c0 ff ff`, then `c1 00 00`).

## Contents

| Path | What it is |
| --- | --- |
| `F4B_RecordIDs.fmp12.gz` | The database, gzip-compressed. `gunzip` gives FileMaker's file byte for byte. |
| `F4B_RecordIDs.xml.gz` | Its Save a Copy as XML (FMSaveAsXML 2.3.0.0), written by `FMDeveloperTool --saveAsXML` (FileMaker Server 26.0.2), gzip-compressed. |
| `gen_recordids.diff` | The change to `server/testdata/dataapi/gen_reference.py` that generated the design. |

Uncompressed SHA-256:

```text
7228c5596f988a5c1d7e5da1441b1b9e8c3e750da8d3cd27d8af2aa4080000c8  F4B_RecordIDs.fmp12
2969890e172e1f55d7189475dba03008ab7854c5d55f99c44af61da673fc5201  F4B_RecordIDs.xml
```

## How it was made

1. `gen_reference.py` with `gen_recordids.diff` applied writes the design of
   the Data API reference file (`server/testdata/dataapi/`) plus one table,
   `Seq`:
   - `SeqNo`, a serial number;
   - `cRecID`, a stored calculation `Get ( RecordID )`;
   - `gSeqReport`, a global text.

   It also adds a layout `Seq` and two scripts. `Make 1000 Seq` creates 1,000
   records and commits. `Build Seq Records` runs it 90 times and writes a
   count to `gSeqReport`.
2. `FMUpgradeTool --generateDBFile` (FileMaker Server 26.0.2) compiled that
   XML into an empty `.fmp12`.
3. FileMaker Pro 26.0.2 opened the file and ran `Build Seq Records`. Records
   were only created, never deleted, so FileMaker numbered both `SeqNo` and the
   record ID from 1 to 90,000. The other tables of the reference design are
   empty.
4. `FMDeveloperTool --saveAsXML` wrote the XML of the filled file.

The test compares each record's decoded record ID with its `SeqNo`, not with
`cRecID`, because a migration does not carry a stored calculation's value over.

## Provenance

Original work, contributed under the repository's GPL-3.0-only terms. The
design and its generator are this project's own (see
`server/testdata/dataapi/README.md`). The records are serial numbers that
FileMaker generated. No vendor sample, customer data, screenshot, licence or
credential is included. The accounts are those of the reference design, with
blank passwords: `admin`, `api_rw`, `api_ro` and `noapi`. FileMaker's `[Guest]`
account is disabled; the `PasswordEncrypted` value the XML shows for it is
FileMaker's own, as in the reference file's XML, and no password was set. Built and verified by Claude Code (Claude Opus 5.5) in a
disposable, network-isolated lab, driving FileMaker Pro through Windows UI
Automation.
