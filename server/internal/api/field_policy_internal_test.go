package api

import (
	"testing"

	"github.com/file4base/file4base-app/server/internal/containermeta"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/sourcetext"
	"github.com/stretchr/testify/assert"
)

func TestNormalizeFieldKey(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"salary", "salary"},
		{"Salary", "salary"},
		{" salary ", "salary"},
		{"salary[1]", "salary"},
		{"Salary[2]", "salary"},
		{"Members::salary", "salary"},
		{"Members::Salary[2]", "salary"},
		{"Orders::Members::salary[3]", "salary"},
		{"salary[]", "salary[]"},
		{"salary[0]", "salary[0]"},
		{"salary[01]", "salary[01]"},
	} {
		assert.Equal(t, tc.want, normalizeFieldKey(tc.in), tc.in)
	}
}

func TestFieldPolicyStripMetadata(t *testing.T) {
	policy := fieldPolicy{
		"salary": schema.FieldNoAccess,
		"secret": schema.FieldNoAccess,
		"note":   schema.FieldViewOnly,
	}

	allHidden := map[string]interface{}{
		"full_name": "Sophie",
		"salary":    "1200",
		"salary[2]": "1300",
		"note":      "first",
		sourcetext.Key: map[string]string{
			"salary":    "approx 1200",
			"salary[2]": "approx 1300",
		},
		containermeta.Key: map[string]containermeta.Entry{
			"secret":    {Filename: "pay.pdf"},
			"secret[2]": {Filename: "bonus.pdf"},
		},
	}
	policy.strip(allHidden)
	assert.NotContains(t, allHidden, "salary")
	assert.NotContains(t, allHidden, "salary[2]")
	assert.Equal(t, "first", allHidden["note"])
	assert.Equal(t, "Sophie", allHidden["full_name"])
	assert.NotContains(t, allHidden, sourcetext.Key)
	assert.NotContains(t, allHidden, containermeta.Key)

	mixed := map[string]interface{}{
		"full_name": "Sophie",
		"salary":    "1200",
		sourcetext.Key: map[string]string{
			"salary":    "approx 1200",
			"full_name": "Sophie",
		},
		containermeta.Key: map[string]containermeta.Entry{
			"secret":   {Filename: "pay.pdf"},
			"contract": {Filename: "contract.pdf"},
		},
	}
	policy.strip(mixed)
	assert.Equal(t, map[string]string{"full_name": "Sophie"}, mixed[sourcetext.Key])
	assert.Equal(t, map[string]containermeta.Entry{"contract": {Filename: "contract.pdf"}}, mixed[containermeta.Key])
}
