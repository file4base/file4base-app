package fmodata

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseQueryOptions(t *testing.T) {
	q := url.Values{
		"$select":  {"Code, Name"},
		"$filter":  {"(Status eq 'Active' and Balance ge 100) or startswith(Name, 'Al')"},
		"$orderby": {"Balance desc, Code asc"},
		"$top":     {"10"},
		"$skip":    {"5"},
		"$count":   {"true"},
	}
	opts, err := parseQueryOptions(q, true)
	require.NoError(t, err)
	require.Equal(t, []string{"Code", "Name"}, opts.Select)
	require.NotNil(t, opts.Top)
	require.Equal(t, 10, *opts.Top)
	require.Equal(t, 5, opts.Skip)
	require.True(t, opts.Count)
	require.Equal(t, []orderTerm{
		{Field: "Balance", Desc: true},
		{Field: "Code", Desc: false},
	}, opts.OrderBy)

	resolve := func(s string) (string, bool) { return s, true }
	ok1, err := opts.Filter.eval(map[string]any{"Status": "Active", "Balance": 150, "Name": "Beta"}, resolve)
	require.NoError(t, err)
	require.True(t, ok1)

	ok2, err := opts.Filter.eval(map[string]any{"Status": "Closed", "Balance": 0, "Name": "Alpha"}, resolve)
	require.NoError(t, err)
	require.True(t, ok2)

	ok3, err := opts.Filter.eval(map[string]any{"Status": "Closed", "Balance": 0, "Name": "Beta"}, resolve)
	require.NoError(t, err)
	require.False(t, ok3)
}

func TestParseQueryOptionsRejectsMalformed(t *testing.T) {
	for _, q := range []url.Values{
		{"$unknown": {"1"}},
		{"$top": {"-1"}},
		{"$skip": {"abc"}},
		{"$count": {"maybe"}},
		{"$orderby": {"Name side"}},
		{"$filter": {"Name eq 'unterminated"}},
		{"$filter": {"contains(Name)"}},
		{"$select": {"Name,"}},
	} {
		_, err := parseQueryOptions(q, true)
		require.Error(t, err, "query %v should be rejected", q)
	}
}
