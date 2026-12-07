package data

import (
	"context"
	"fmt"
	"strings"

	"github.com/file4base/file4base-app/server/internal/dbal"
)

// Find on a field along a path (#194): a criterion on a field of an occurrence
// several relationships away from the searched table's occurrence finds the
// records that have a chain of related records ending in one the criterion
// matches. The chain is the path the layout's field reads (see walkOf), each
// hop joined as relatedCriterionClause joins one relationship, so a record is
// found as its field shows it in Browse mode.

// pathFindTarget resolves the path of a criterion along a path, once, from the
// searched table's occurrence (the criterion's Occurrence).
func pathFindTarget(ctx context.Context, s *Service, tableName string, crit FindCriterion) (relatedFindTarget, error) {
	walk, err := s.walkOf(ctx, tableName, strings.TrimSpace(crit.Occurrence), trimmedPath(crit.OccurrencePath))
	if err != nil {
		return relatedFindTarget{}, err
	}
	for _, h := range walk.hops {
		if h.to.External != nil {
			return relatedFindTarget{}, fmt.Errorf("%w: a criterion along a path through another solution's table is not supported yet",
				ErrInvalidValue)
		}
	}
	last := walk.plans[len(walk.plans)-1]
	return relatedFindTarget{
		TableName:    last.table,
		Fields:       last.fields,
		Relationship: strings.Join(trimmedPath(crit.OccurrencePath), " → "),
		Path:         walk,
	}, nil
}

// pathCriterionClause turns a criterion along a path into a condition on the
// record being searched: it matches when a chain of related records along the
// path ends in a record the criterion matches. Each hop is one EXISTS nested
// in the one before it; every hop's match fields must hold something, and
// meet, as they do for a related criterion. fields are the searched table's.
func pathCriterionClause(
	dialect dbal.Dialect, tableName string, fields fieldSet, crit FindCriterion,
	target relatedFindTarget, idx *int, values *[]interface{},
) (string, error) {
	walk := target.Path
	n := len(walk.plans)
	alias := func(i int) string { return fmt.Sprintf("f4b_path%d", i) }

	last := walk.plans[n-1]
	if err := checkField(last.fields, last.table, crit.FieldName); err != nil {
		return "", err
	}
	cond, err := criterionClause(dialect, alias(n-1)+"."+dialect.QuoteIdentifier(crit.FieldName),
		last.fields[crit.FieldName], crit, idx, values)
	if err != nil {
		return "", err
	}
	for i := n - 1; i >= 0; i-- {
		parent, parentFields := dialect.QuoteIdentifier(tableName), fields
		if i > 0 {
			parent, parentFields = alias(i-1), walk.plans[i-1].fields
		}
		hop := walk.plans[i]
		var conditions []string
		for _, t := range hop.terms {
			if t.Op == cartesian {
				continue
			}
			parentKey := keyColumnOf(dialect, parent, parentFields, t.SourceColumn)
			child := keyColumnOf(dialect, alias(i), hop.fields, t.TargetColumn)
			conditions = append(conditions, notEmpty(dialect, parentKey.sql), notEmpty(dialect, child.sql),
				keysMeet(dialect, child, t.Op, parentKey))
		}
		cond = fmt.Sprintf("EXISTS (SELECT 1 FROM %s %s WHERE %s)",
			dialect.QuoteIdentifier(hop.table), alias(i), strings.Join(append(conditions, cond), " AND "))
	}
	return "(" + cond + ")", nil
}

// trimmedPath is the occurrences of a path as given, each trimmed, with the
// empty ones left out.
func trimmedPath(path []string) []string {
	out := make([]string, 0, len(path))
	for _, name := range path {
		if name = strings.TrimSpace(name); name != "" {
			out = append(out, name)
		}
	}
	return out
}
