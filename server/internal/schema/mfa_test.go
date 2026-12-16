package schema

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerifyAndConsumeTOTP_BlocksReplayAndAdvances(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	defer db.Close()

	secret, err := GenerateMFASecret()
	require.NoError(t, err)

	base := time.Unix(1_700_000_010, 0).UTC()
	codeCurr, err := ComputeTOTPCode(secret, base)
	require.NoError(t, err)
	codeNext, err := ComputeTOTPCode(secret, base.Add(30*time.Second))
	require.NoError(t, err)

	assert.True(t, verifyAndConsumeTOTP(db, "u1", secret, codeCurr, base), "first use of code must succeed")
	assert.False(t, verifyAndConsumeTOTP(db, "u1", secret, codeCurr, base), "replay in the same 30s window must fail")
	assert.False(t, verifyAndConsumeTOTP(db, "u1", secret, codeCurr, base.Add(30*time.Second)), "replaying an earlier step during ±1 drift window must fail")
	assert.True(t, verifyAndConsumeTOTP(db, "u1", secret, codeNext, base), "subsequent step code must succeed")

	// Clearing state on disable allows fresh enrollment later.
	clearTOTPReplay(db, "u1")
	assert.True(t, verifyAndConsumeTOTP(db, "u1", secret, codeCurr, base))
}
