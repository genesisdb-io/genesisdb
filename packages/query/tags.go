package query

import (
	"fmt"
	"strings"

	"github.com/genesisdb-io/genesisdb/v2/packages/core"
)

// Tag predicates. For the tags field of the event alias, e.tags IN ('a', 'b')
// matches events that carry at least one listed tag. Untagged events never
// match. Two such predicates joined with AND require both on the same event.

// filtersEvents follows full projections through nested subqueries. Once a
// projection produces rows, tags is an ordinary field, not event metadata.
func (q *Query) filtersEvents() bool {
	for q.From.Subquery != nil {
		q = q.From.Subquery
		if q.Grouping != nil || (!q.Projection.IsFullEvent && len(q.Projection.Fields) != 0) {
			return false
		}
	}
	return true
}

// referencesTagsOutsideFilter prevents the projected-row fallback in
// resolveFieldPath from reading payload data for an event metadata field.
func (q *Query) referencesTagsOutsideFilter() bool {
	field := q.Alias() + ".tags"
	usesTags := func(expression string) bool {
		if !strings.Contains(expression, field) {
			return false
		}
		// Keep aggregate arguments visible while masking string literals.
		flat := strings.NewReplacer("(", " ", ")", " ").Replace(expression)
		mask, err := clauseMask(flat)
		if err != nil {
			return true
		}
		for _, part := range strings.FieldsFunc(mask, func(r rune) bool {
			return strings.ContainsRune(" \t\r\n,+-*/<>=!", r)
		}) {
			if part == field {
				return true
			}
		}
		return false
	}
	if q.Ordering != nil && usesTags(q.Ordering.Field) {
		return true
	}
	if q.Grouping != nil && (usesTags(q.Grouping.Field) || usesTags(q.Grouping.Having)) {
		return true
	}
	for _, projected := range q.Projection.Fields {
		if usesTags(projected.Expression) {
			return true
		}
	}
	return false
}

// validateTagConditions checks every e.tags IN comparison of a condition:
// one or more quoted literals, each a valid tag.
func validateTagConditions(condition, alias string) error {
	for _, operator := range []string{" OR ", " AND "} {
		if parts := conditionParts(condition, operator); len(parts) > 1 {
			for _, part := range parts {
				if err := validateTagConditions(part, alias); err != nil {
					return err
				}
			}
			return nil
		}
	}
	left, operator, right, ok := splitComparison(condition)
	if !ok || left != alias+".tags" {
		return nil
	}
	if operator != " IN " {
		return fmt.Errorf("invalid WHERE condition %q: %s.tags supports only IN", condition, alias)
	}
	list := strings.TrimSpace(right)
	if !strings.HasPrefix(list, "(") || !strings.HasSuffix(list, ")") || !allQuoted(list) {
		return fmt.Errorf("invalid WHERE condition %q: %s.tags IN expects a list of one or more quoted tags", condition, alias)
	}
	for _, tag := range splitValueList(list) {
		if err := core.ValidateTagToken(tag); err != nil {
			return fmt.Errorf("invalid WHERE condition %q: %v", condition, err)
		}
	}
	return nil
}

// tagOnlyGroups returns the tag groups of a condition that consists of
// e.tags IN comparisons joined with AND and nothing else. The index answers
// such a condition exactly, without loading any event.
func tagOnlyGroups(condition, alias string) ([][]string, bool) {
	if hasTopLevelOr(condition) {
		return nil, false
	}
	var groups [][]string
	for _, part := range splitConditionTopLevel(condition, " AND ") {
		left, operator, right, ok := splitComparison(part)
		if !ok || left != alias+".tags" || operator != " IN " || !allQuoted(right) {
			return nil, false
		}
		groups = append(groups, splitValueList(right))
	}
	return groups, len(groups) > 0
}
