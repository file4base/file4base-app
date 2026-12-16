package calc

import (
	"testing"

	"github.com/shopspring/decimal"
)

type stubDesign struct{}

func (stubDesign) FieldNames(_, layout string) ([]string, error) {
	if layout == "API_Customers" {
		return []string{"Name", "City"}, nil
	}
	return nil, nil
}
func (stubDesign) LayoutNames(string) ([]string, error) { return []string{"Customers", "-", "API_Customers"}, nil }
func (stubDesign) ScriptNames(string) ([]string, error) { return []string{"API_Success", "Self Check"}, nil }
func (stubDesign) ValueListNames(string) ([]string, error) { return []string{"Countries", "Statuses"}, nil }
func (stubDesign) TableNames(string) ([]string, error) { return []string{"Customers", "Orders"}, nil }

type designCtx struct {
	*RecordContext
	stubDesign
}

func TestDesignFunctions(t *testing.T) {
	ctx := &designCtx{RecordContext: &RecordContext{}}
	cases := map[string]string{
		`FieldNames ( "" ; "API_Customers" )`: "Name\rCity",
		`LayoutNames ( "" )`:                    "Customers\r-\rAPI_Customers",
		`ScriptNames ( "" )`:                    "API_Success\rSelf Check",
		`ValueListNames ( "" )`:                 "Countries\rStatuses",
		`TableNames ( "" )`:                     "Customers\rOrders",
	}
	for formula, want := range cases {
		expr, err := Parse(formula)
		if err != nil {
			t.Fatalf("%s: %v", formula, err)
		}
		got, err := EvaluateValue(expr, ctx)
		if err != nil {
			t.Fatalf("%s: %v", formula, err)
		}
		if got.Text(nil) != want {
			t.Errorf("%s = %q, want %q", formula, got.Text(nil), want)
		}
		// Context without Design interface returns empty string cleanly.
		plain, err := EvaluateValue(expr, &RecordContext{})
		if err != nil {
			t.Fatalf("%s (plain): %v", formula, err)
		}
		if plain.Text(nil) != "" {
			t.Errorf("%s (plain) = %q, want empty", formula, plain.Text(nil))
		}
	}
}

func TestTimeValueStoreAsTimestamp(t *testing.T) {
	expr, err := Parse("d")
	if err != nil {
		t.Fatal(err)
	}
	inDay, err := EvaluateRepetition(expr, &RecordContext{Record: Record{"d": TimeValue(decimal.NewFromInt(3661))}}, ResultTimestamp, 1)
	if err != nil {
		t.Fatalf("in-day time: %v", err)
	}
	if inDay != "0001-01-01T01:01:01Z" {
		t.Errorf("in-day = %v, want 0001-01-01T01:01:01Z", inDay)
	}
	neg, err := EvaluateRepetition(expr, &RecordContext{Record: Record{"d": TimeValue(decimal.NewFromInt(-1800))}}, ResultTimestamp, 1)
	if err != nil {
		t.Fatalf("negative duration: %v", err)
	}
	if neg != nil {
		t.Errorf("negative duration = %v, want nil", neg)
	}
	over, err := EvaluateRepetition(expr, &RecordContext{Record: Record{"d": TimeValue(decimal.NewFromInt(91815))}}, ResultTimestamp, 1)
	if err != nil {
		t.Fatalf("over-24h duration: %v", err)
	}
	if over != nil {
		t.Errorf("over-24h duration = %v, want nil", over)
	}
}
