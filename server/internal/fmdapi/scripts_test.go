package fmdapi

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseScriptHooks(t *testing.T) {
	body := Value{
		Kind: KindObject,
		Members: []Member{
			{Key: "script.prerequest", Value: Value{Kind: KindString, Text: "Pre"}},
			{Key: "script.prerequest.param", Value: Value{Kind: KindString, Text: "p1"}},
			{Key: "script.presort", Value: Value{Kind: KindString, Text: "Sort"}},
			{Key: "script", Value: Value{Kind: KindString, Text: "Post"}},
			{Key: "script.param", Value: Value{Kind: KindString, Text: "p3"}},
		},
	}

	hooks := parseScriptHooks(body)
	require.True(t, hooks.hasAny())
	require.True(t, hooks.prerequest.present)
	require.Equal(t, "Pre", hooks.prerequest.name)
	require.Equal(t, "p1", hooks.prerequest.param)
	require.True(t, hooks.presort.present)
	require.Equal(t, "Sort", hooks.presort.name)
	require.Empty(t, hooks.presort.param)
	require.True(t, hooks.post.present)
	require.Equal(t, "Post", hooks.post.name)
	require.Equal(t, "p3", hooks.post.param)

	empty := parseScriptHooks(Value{Kind: KindObject})
	require.False(t, empty.hasAny())
}

func TestAppendAndPrependScriptOutcomes(t *testing.T) {
	// Empty scriptResult is omitted; key order is prerequest -> presort -> post -> tail.
	pre := scriptOutcome{ran: true, result: "ok", code: 0}
	presort := scriptOutcome{ran: true, result: "", code: 3}
	post := scriptOutcome{ran: true, result: "done", code: 0}
	out := prependScriptOutcomes(pre, presort, post, Object{{Key: "recordId", Value: "5"}})

	require.Equal(t, Object{
		{Key: "scriptResult.prerequest", Value: "ok"},
		{Key: "scriptError.prerequest", Value: "0"},
		{Key: "scriptError.presort", Value: "3"},
		{Key: "scriptResult", Value: "done"},
		{Key: "scriptError", Value: "0"},
		{Key: "recordId", Value: "5"},
	}, out)
}

func TestSessionVariablesIsolationAndCleanup(t *testing.T) {
	h, _ := testHandler(Config{})

	tokA := "token-a"
	tokB := "token-b"
	hashA := hashToken(tokA)
	hashB := hashToken(tokB)

	h.setSessionVar(hashA, "$$Mode", "fast")
	h.setSessionVar(hashA, "$$Empty", "")
	h.setSessionVar(hashB, "$$Mode", "slow")

	varsA := h.snapshotSessionVars(hashA)
	require.Equal(t, map[string]string{"$$mode": "fast"}, varsA)

	// Clearing by setting empty string deletes the key.
	h.setSessionVar(hashA, "$$Mode", "")
	require.Empty(t, h.snapshotSessionVars(hashA))

	// Re-set for session A and verify session cleanup on logout removes both globals and vars.
	h.setSessionVar(hashA, "$$Keep", "123")
	h.clearSessionGlobals(tokA)
	require.Empty(t, h.snapshotSessionVars(hashA))
	require.Equal(t, map[string]string{"$$mode": "slow"}, h.snapshotSessionVars(hashB))
}
