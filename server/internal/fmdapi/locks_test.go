package fmdapi

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTryLockRecord(t *testing.T) {
	h, _ := testHandler(Config{})

	// Acquiring a record lock blocks a second concurrent caller on the same record
	// regardless of database/table casing.
	rel1, ok := h.tryLockRecord("F4B_Ref", "Customers", "rec-5")
	require.True(t, ok)
	require.NotNil(t, rel1)

	relDup, ok := h.tryLockRecord("f4b_ref", "customers", "rec-5")
	require.False(t, ok)
	require.Nil(t, relDup)

	// Different records, tables, and databases remain independent.
	relOtherRow, ok := h.tryLockRecord("F4B_Ref", "Customers", "rec-6")
	require.True(t, ok)
	relOtherTable, ok := h.tryLockRecord("F4B_Ref", "Orders", "rec-5")
	require.True(t, ok)
	relOtherDB, ok := h.tryLockRecord("OtherDB", "Customers", "rec-5")
	require.True(t, ok)
	relOtherRow()
	relOtherTable()
	relOtherDB()

	// Releasing rel1 twice is idempotent and does not release a subsequent holder.
	rel1()
	rel2, ok := h.tryLockRecord("F4B_Ref", "Customers", "rec-5")
	require.True(t, ok)
	rel1() // stale release call must be a no-op

	relBlocked, ok := h.tryLockRecord("F4B_Ref", "Customers", "rec-5")
	require.False(t, ok)
	require.Nil(t, relBlocked)

	rel2()
	rel3, ok := h.tryLockRecord("F4B_Ref", "Customers", "rec-5")
	require.True(t, ok)
	rel3()

	// Empty rowID and nil handler degrade safely without blocking.
	var nilHandler *Handler
	relNil, ok := nilHandler.tryLockRecord("db", "tbl", "rec-1")
	require.True(t, ok)
	relNil()
	relEmpty, ok := h.tryLockRecord("db", "tbl", "")
	require.True(t, ok)
	relEmpty()
}
