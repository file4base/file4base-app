package migration

import (
	"fmt"
	"sort"
	"strings"

	"github.com/file4base/file4base-app/server/internal/schema"
)

// maxListedRestrictions is how many of a privilege set's restrictions its
// report item names before counting the rest.
const maxListedRestrictions = 10

// privilegeRecordRestrictions reads, for each privilege set with custom
// record privileges, what they withhold: the fields its accounts may not
// see or change, and the tables whose records they may not view, edit,
// create or delete, or only those a calculation allows. File4Base enforces
// neither yet (#233), so these are reported, not migrated. Keyed by the
// set's name in lower case; listed is false when the file defines no
// privilege set, so that what they grant is not known. The entries for
// tables and fields created later (type "New") are left out, as layouts
// created later are.
func privilegeRecordRestrictions(root *xmlNode) (out map[string][]string, listed bool) {
	out = map[string][]string{}
	sets := catalogDefinitions(root, []string{"PrivilegeSetsCatalog"}, "PrivilegeSet")
	for _, set := range sets {
		name := strings.ToLower(strings.TrimSpace(firstAttr(set, "name")))
		records := childPath(set, "access", "Records")
		if records == nil {
			records = findFirstChild(set, "Records")
		}
		if name == "" || records == nil {
			continue
		}
		if !strings.EqualFold(firstAttr(records, "Custom"), "true") {
			// One privilege for the records of every table: [Read-Only
			// Access] writes View="ReadOnly", [Data Entry Only]
			// Create="True" Edit="True" Delete="True".
			if w := allRecordsWithheld(records); w != "" {
				out[name] = []string{"the records of every table (" + w + ")"}
			}
			continue
		}
		var found []string
		for _, t := range findNodes(records, "Table") {
			if strings.EqualFold(firstAttr(t, "type"), "New") {
				continue
			}
			ref := findFirstChild(t, "BaseTableReference")
			if ref == nil {
				continue
			}
			table := strings.TrimSpace(firstAttr(ref, "name"))
			if table == "" {
				continue
			}
			var ops []string
			for _, op := range []string{"View", "Edit", "Create", "Delete"} {
				if n := findFirstChild(t, op); n != nil {
					if a := withheldAccess(n); a != "" {
						ops = append(ops, strings.ToLower(op)+" "+a)
					}
				}
			}
			if len(ops) > 0 {
				found = append(found, fmt.Sprintf("records of %s (%s)", table, strings.Join(ops, ", ")))
			}
			fields := findFirstChild(t, "Fields")
			if fields == nil {
				continue
			}
			if !strings.EqualFold(firstAttr(fields, "access"), "Custom") {
				if a := withheldAccess(fields); a != "" {
					found = append(found, fmt.Sprintf("every field of %s (%s)", table, a))
				}
				continue
			}
			for _, f := range findNodes(fields, "Field") {
				if strings.EqualFold(firstAttr(f, "type"), "New") {
					continue
				}
				fref := findFirstChild(f, "FieldReference")
				if fref == nil {
					continue
				}
				if a := withheldAccess(f); a != "" {
					found = append(found, fmt.Sprintf("%s::%s (%s)", table, strings.TrimSpace(firstAttr(fref, "name")), a))
				}
			}
		}
		if len(found) > 0 {
			out[name] = found
		}
	}
	return out, len(sets) > 0
}

// allRecordsWithheld says what a privilege set's records privilege for
// every table withholds, or "" when it grants every record operation.
func allRecordsWithheld(records *xmlNode) string {
	switch view := strings.TrimSpace(firstAttr(records, "View")); {
	case strings.EqualFold(view, "NoAccess"):
		return "no access"
	case strings.EqualFold(view, "ReadOnly"):
		return "read-only"
	case view != "" && !strings.EqualFold(view, "ReadWrite"):
		return "view " + view
	}
	var denied []string
	for _, op := range []string{"Create", "Edit", "Delete"} {
		if v := strings.TrimSpace(firstAttr(records, op)); v != "" && !strings.EqualFold(v, "True") {
			denied = append(denied, strings.ToLower(op)+" no access")
		}
	}
	return strings.Join(denied, ", ")
}

// withheldAccess says what a record or field privilege withholds, or ""
// when it grants full access: "no access", "read-only", or "limited by a
// calculation". Any other value FileMaker writes is named as it is, so that
// nothing is taken for full access without being known as such.
func withheldAccess(n *xmlNode) string {
	a := strings.TrimSpace(firstAttr(n, "access"))
	switch {
	case strings.EqualFold(a, "NoAccess"):
		return "no access"
	case strings.EqualFold(a, "ReadOnly"):
		return "read-only"
	case strings.EqualFold(a, "Limited"), findFirstChild(n, "Calculation") != nil:
		return "limited by a calculation"
	case a == "", strings.EqualFold(a, "ReadWrite"):
		return ""
	default:
		return a
	}
}

// recordPrivilegeItems reports, as an action to take, each privilege set
// whose record or field privileges were not migrated, with the accounts
// that use it: once given a password they read and change through every
// client and API what FileMaker withheld from them.
func recordPrivilegeItems(users []schema.BundleAccount, setOf map[string]string, restrictions map[string][]string) []ReportItem {
	accounts := map[string][]string{}
	for _, u := range users {
		set := setOf[u.ID]
		if len(restrictions[strings.ToLower(set)]) == 0 {
			continue
		}
		accounts[set] = append(accounts[set], u.Username)
	}
	sets := make([]string, 0, len(accounts))
	for set := range accounts {
		sets = append(sets, set)
	}
	sort.Strings(sets)
	var items []ReportItem
	for _, set := range sets {
		withheld := restrictions[strings.ToLower(set)]
		listed := withheld
		more := ""
		if len(listed) > maxListedRestrictions {
			listed = listed[:maxListedRestrictions]
			more = fmt.Sprintf(" and %d more", len(withheld)-maxListedRestrictions)
		}
		items = append(items, ReportItem{
			Category: CategoryManualActionRequired, Domain: "privilege", SourceName: set, TargetName: strings.Join(accounts[set], ", "),
			Detail: fmt.Sprintf("Privilege set %q withholds %s%s. File4Base does not enforce record or field privileges yet (#233), so they were not migrated: "+
				"once given a password, its account(s) read and change these through every client and API, the Data API included. "+
				"Keep them disabled, or restrict them in Manage Security (layouts, tables), before giving them a password",
				set, strings.Join(listed, "; "), more),
		})
	}
	return items
}

// recordPrivilegesUnknownItems reports, for a source that does not show
// what privilege sets grant, that their record and field privileges could
// not be read: an owner's set grants everything and is left out.
func recordPrivilegesUnknownItems(setsByRole map[string][]string) []ReportItem {
	var sets []string
	for _, role := range []string{"admin", "user"} {
		sets = append(sets, setsByRole[role]...)
	}
	if len(sets) == 0 {
		return nil
	}
	return []ReportItem{{
		Category: CategoryManualActionRequired, Domain: "privilege", SourceName: strings.Join(sets, ", "),
		Detail: fmt.Sprintf("The document does not show the record and field privileges of privilege set(s) %s, and File4Base does not enforce them yet (#233): "+
			"review in FileMaker which fields and records they withhold, and restrict their accounts in Manage Security before giving them a password", quoteList(sets)),
	}}
}
