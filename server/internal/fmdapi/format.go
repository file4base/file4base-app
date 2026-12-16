package fmdapi

import (
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/file4base/file4base-app/server/internal/calc"
	"github.com/file4base/file4base-app/server/internal/containermeta"
	"github.com/file4base/file4base-app/server/internal/data"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/repetition"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/sourcetext"
	"github.com/shopspring/decimal"
)

// RFC 8259 JSON number token grammar:
// Optional '-', integer (0 or [1-9][0-9]*), optional fraction (\.[0-9]+), optional exponent ([eE][+-]?[0-9]+).
var reJSONNumber = regexp.MustCompile(`^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?$`)

// isValidJSONNumber reports whether s can be emitted verbatim as a JSON number.
func isValidJSONNumber(s string) bool {
	return reJSONNumber.MatchString(s)
}

func formatFieldValue(
	req *http.Request,
	h *Handler,
	database string,
	rowID string,
	f schema.LayoutField,
	rep int,
	row map[string]interface{},
	dateFmt int,
	roundsNumbers bool,
	evalFn func(schema.LayoutField, int, map[string]interface{}) (any, bool),
	summaryFn func(schema.LayoutField) (any, bool),
) any {
	return formatFieldValueWithSession(req, h, database, rowID, f, rep, row, dateFmt, roundsNumbers, evalFn, summaryFn, "")
}

func formatFieldValueWithSession(
	req *http.Request,
	h *Handler,
	database string,
	rowID string,
	f schema.LayoutField,
	rep int,
	row map[string]interface{},
	dateFmt int,
	roundsNumbers bool,
	evalFn func(schema.LayoutField, int, map[string]interface{}) (any, bool),
	summaryFn func(schema.LayoutField) (any, bool),
	sessionHash string,
) any {
	kind, result := f.Column.FieldKind()
	repKey := repetition.Key(f.Column.Name, rep)
	rawVal := row[repKey]
	texts, _ := row[sourcetext.Key].(map[string]string)
	srcText, hasSrc := texts[repKey]

	// Summary fields are aggregated over the full table found set.
	if kind == "summary" && summaryFn != nil {
		if sv, ok := summaryFn(f); ok {
			rawVal = sv
			hasSrc = false
		}
	}

	// Evaluate calculation fields when stored/unstored value is nil, Time
	// calculation over permissive duration, or unstored calculation (so
	// calculations referencing globals see per-session PATCH .../globals edits).
	unstoredCalc := false
	if kind == "calculation" && f.Column.CalculationFormula != nil {
		if stored := data.ReadStoredCalculation(*f.Column.CalculationFormula).Stored; stored != nil && !*stored {
			unstoredCalc = true
		}
	}
	if kind == "calculation" && evalFn != nil && (rawVal == nil || result == "time" || (unstoredCalc && result != "container")) {
		if ev, ok := evalFn(f, rep, row); ok {
			rawVal = ev
			hasSrc = false
		}
	}

	// Container fields / container calculations emit streaming URLs (or a plain
	// text literal when a session set the global container via PATCH .../globals).
	if result == "container" {
		if rawVal == nil {
			return ""
		}
		if pt, ok := rawVal.(plainContainerText); ok {
			return string(pt)
		}
		b64, _ := rawVal.(string)
		if strings.TrimSpace(b64) == "" {
			return ""
		}
		filename, mimeType := "", ""
		if meta, ok := row[containermeta.Key].(map[string]containermeta.Entry); ok {
			if e, ok := meta[repKey]; ok {
				filename, mimeType = e.Filename, e.MimeType
			}
		}
		return h.containerURLForSession(req, database, f.TableName, rowID, repKey, filename, mimeType, sessionHash, f.Column.Options().Global)
	}

	// A calculation whose column holds a rounding of its number (SQLite's
	// double) is written as PostgreSQL's exact
	// column gives it, through the same formatting. PostgreSQL's column is
	// exact: what it keeps beside it is a display text, written as it is.
	if roundsNumbers && hasSrc && kind == "calculation" && result == "number" && dbal.RoundingOf(dbal.EngineSQLite, srcText, rawVal) {
		rawVal, hasSrc = strings.TrimSpace(srcText), false
	}

	if hasSrc {
		switch result {
		case "number":
			return formatNumberSourceText(srcText)
		case "date":
			return formatDateText(srcText, dateFmt)
		case "time":
			return formatTimeSourceText(srcText)
		case "timeStamp":
			return formatTimestampSourceText(srcText, dateFmt)
		default:
			return srcText
		}
	}

	if rawVal == nil {
		return ""
	}
	if s, ok := rawVal.(string); ok {
		if s == "" {
			return ""
		}
		if s == "?" {
			return "?"
		}
	}

	switch result {
	case "number":
		v := formatNumberValue(rawVal)
		if kind == "calculation" {
			if rn, ok := v.(RawNumber); ok {
				if sci, ok := formatCalcScientific(string(rn)); ok {
					return RawNumber(sci)
				}
			}
		}
		return v
	case "date":
		return formatDateValue(rawVal, dateFmt)
	case "time":
		return formatTimeValue(rawVal)
	case "timeStamp":
		return formatTimestampValue(rawVal, dateFmt)
	default:
		return formatTextValue(rawVal)
	}
}

func formatCalcScientific(s string) (string, bool) {
	d, err := decimal.NewFromString(s)
	if err != nil || d.IsZero() {
		return "", false
	}
	abs := d.Abs()
	coef := abs.Coefficient()
	exp := abs.Exponent()
	ten := big.NewInt(10)
	for {
		q, r := new(big.Int).QuoRem(coef, ten, new(big.Int))
		if r.Sign() != 0 {
			break
		}
		coef, exp = q, exp+1
	}
	digits := coef.String()
	lead := exp + int32(len(digits)) - 1
	if lead < 18 || exp < 3 {
		return "", false
	}
	mantissa := digits[:1] + "." + digits[1:]
	if len(digits) == 1 {
		mantissa += "0"
	}
	sign := ""
	if d.IsNegative() {
		sign = "-"
	}
	return fmt.Sprintf("%s%sE%+03d", sign, mantissa, lead), true
}

func formatNumberSourceText(s string) any {
	// FileMaker Data API strips group commas (US locale) and normalizes leading ".5" to "0.5".
	clean := strings.ReplaceAll(s, ",", "")
	if strings.HasPrefix(clean, ".") {
		clean = "0" + clean
	} else if strings.HasPrefix(clean, "-.") {
		clean = "-0" + clean[1:]
	}
	if isValidJSONNumber(clean) {
		return RawNumber(clean)
	}
	return clean
}

func formatTextValue(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	case time.Time:
		return formatDateTime(x, 0)
	case decimal.Decimal:
		return dbal.TrimNumericText(x.String())
	case float64:
		return formatJSNumber(x)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case bool:
		if x {
			return "1"
		}
		return "0"
	default:
		return fmt.Sprint(x)
	}
}

func formatNumberValue(v any) any {
	switch x := v.(type) {
	case RawNumber:
		return x
	case bool:
		if x {
			return RawNumber("1")
		}
		return RawNumber("0")
	case int:
		return RawNumber(strconv.Itoa(x))
	case int64:
		return RawNumber(strconv.FormatInt(x, 10))
	case float64:
		return RawNumber(formatJSNumber(x))
	case decimal.Decimal:
		s := dbal.TrimNumericText(x.String())
		if s == "" || s == "-0" {
			return RawNumber("0")
		}
		if isValidJSONNumber(s) {
			return RawNumber(s)
		}
		return s
	case string:
		if x == "" {
			return ""
		}
		if isValidJSONNumber(x) {
			return RawNumber(x)
		}
		return x
	default:
		s := fmt.Sprint(x)
		if isValidJSONNumber(s) {
			return RawNumber(s)
		}
		return s
	}
}

func formatDateText(s string, dateFmt int) string {
	if y, m, d, ok := parseAnyDate(s); ok {
		return formatYMD(y, m, d, dateFmt)
	}
	return s
}

func formatDateValue(v any, dateFmt int) string {
	switch x := v.(type) {
	case time.Time:
		x = x.UTC()
		return formatYMD(x.Year(), int(x.Month()), x.Day(), dateFmt)
	case string:
		if y, m, d, ok := parseAnyDate(x); ok {
			return formatYMD(y, m, d, dateFmt)
		}
		return x
	default:
		return fmt.Sprint(x)
	}
}

func formatYMD(y, m, d, dateFmt int) string {
	if dateFmt == 2 {
		return fmt.Sprintf("%04d-%02d-%02d", y, m, d)
	}
	return fmt.Sprintf("%02d/%02d/%04d", m, d, y)
}

func parseAnyDate(s string) (int, int, int, bool) {
	s = strings.TrimSpace(s)
	if len(s) >= 10 && s[4] == '-' && s[7] == '-' {
		y, err1 := strconv.Atoi(s[:4])
		m, err2 := strconv.Atoi(s[5:7])
		d, err3 := strconv.Atoi(s[8:10])
		if err1 == nil && err2 == nil && err3 == nil && m >= 1 && m <= 12 && d >= 1 && d <= 31 {
			return y, m, d, true
		}
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Year(), int(t.Month()), t.Day(), true
		}
	}
	return 0, 0, 0, false
}

func formatTimeSourceText(s string) string {
	return s
}

func formatTimeValue(v any) string {
	switch x := v.(type) {
	case time.Time:
		x = x.UTC()
		return formatClock(x.Hour(), x.Minute(), x.Second(), x.Nanosecond())
	case decimal.Decimal:
		return formatDurationSeconds(x)
	case calc.Value:
		switch x.Kind() {
		case "empty":
			return ""
		case "time", "number":
			if secs, ok := parseDurationText(x.Text(nil)); ok {
				return formatDurationSeconds(secs)
			}
		}
		return x.Text(nil)
	case string:
		if secs, ok := parseDurationText(x); ok {
			return formatDurationSeconds(secs)
		}
		if t, err := parseTimestampString(x); err == nil {
			return formatClock(t.Hour(), t.Minute(), t.Second(), t.Nanosecond())
		}
		return x
	default:
		return fmt.Sprint(x)
	}
}

func formatClock(h, m, s, ns int) string {
	base := fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	if ns > 0 {
		frac := strings.TrimRight(fmt.Sprintf("%09d", ns), "0")
		base += "." + frac
	}
	return base
}

func formatDurationSeconds(secs decimal.Decimal) string {
	neg := secs.IsNegative()
	if neg {
		secs = secs.Neg()
	}
	whole := secs.Floor()
	frac := secs.Sub(whole)
	total := whole.IntPart()
	h := total / 3600
	rem := total % 3600
	m := rem / 60
	s := rem % 60
	out := fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	if !frac.IsZero() {
		ns := frac.Mul(decimal.New(1, 9)).Round(0).IntPart()
		if ns > 0 {
			out += "." + strings.TrimRight(fmt.Sprintf("%09d", ns), "0")
		}
	}
	if neg && total > 0 || (neg && !frac.IsZero()) {
		out = "-" + out
	}
	return out
}

func parseDurationText(s string) (decimal.Decimal, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return decimal.Zero, false
	}
	// Avoid misreading ISO timestamps as durations.
	if strings.ContainsAny(s, "T ") || (strings.Count(s, "-") > 1) {
		return decimal.Zero, false
	}
	neg := false
	if strings.HasPrefix(s, "-") {
		neg = true
		s = s[1:]
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return decimal.Zero, false
	}
	h, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return decimal.Zero, false
	}
	m, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || m < 0 || m >= 60 {
		return decimal.Zero, false
	}
	sec := decimal.Zero
	if len(parts) == 3 {
		d, err := decimal.NewFromString(parts[2])
		if err != nil || d.IsNegative() || d.GreaterThanOrEqual(decimal.NewFromInt(60)) {
			return decimal.Zero, false
		}
		sec = d
	}
	total := decimal.NewFromInt(h*3600 + m*60).Add(sec)
	if neg {
		total = total.Neg()
	}
	return total, true
}

func formatTimestampSourceText(s string, dateFmt int) string {
	if t, err := parseTimestampString(s); err == nil {
		return formatDateTime(t, dateFmt)
	}
	return s
}

func formatTimestampValue(v any, dateFmt int) string {
	switch x := v.(type) {
	case time.Time:
		return formatDateTime(x, dateFmt)
	case string:
		if t, err := parseTimestampString(x); err == nil {
			return formatDateTime(t, dateFmt)
		}
		return x
	default:
		return fmt.Sprint(x)
	}
}

func formatDateTime(t time.Time, dateFmt int) string {
	t = t.UTC()
	sep := " "
	if dateFmt == 2 {
		sep = "T"
	}
	return formatYMD(t.Year(), int(t.Month()), t.Day(), dateFmt) + sep + formatClock(t.Hour(), t.Minute(), t.Second(), t.Nanosecond())
}

func parseTimestampString(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04",
		"2006-01-02",
		"01/02/2006 03:04:05.999999999 PM",
		"01/02/2006 03:04:05 PM",
		"01/02/2006 03:04 PM",
		"1/2/2006 3:04:05.999999999 PM",
		"1/2/2006 3:04:05 PM",
		"1/2/2006 3:04 PM",
		"01/02/2006 15:04:05.999999999",
		"01/02/2006 15:04:05",
		"01/02/2006 15:04",
		"1/2/2006 15:04:05.999999999",
		"1/2/2006 15:04:05",
		"1/2/2006 15:04",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid timestamp %q", s)
}
