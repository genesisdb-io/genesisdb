package query

import (
	"fmt"
	"strings"

	"github.com/genesisdb-io/genesisdb/v2/packages/core"
)

const containsTag = " CONTAINS "

func isTagOperator(op string) bool {
	return op == containsTag
}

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

func validateTagConditions(condition, alias string, events bool) error {
	condition = unwrapCondition(condition)
	for _, operator := range []string{" OR ", " AND "} {
		if parts := conditionParts(condition, operator); len(parts) > 1 {
			for _, part := range parts {
				if err := validateTagConditions(part, alias, events); err != nil {
					return err
				}
			}
			return nil
		}
	}
	left, operator, right, ok := splitComparison(condition)
	if !ok || !events || left != alias+".tags" {
		if isTagOperator(operator) {
			return fmt.Errorf("CONTAINS requires event tags in WHERE")
		}
		return nil
	}
	if operator != containsTag || !isQuoted(right) {
		return fmt.Errorf("%s.tags requires CONTAINS followed by one quoted tag", alias)
	}
	return core.ValidateTagToken(unquote(right))
}

// tagOnlyGroups recognizes intersections of tag unions for index-only counts.
// Fall back to normal evaluation rather than distributing OR over AND.
func tagOnlyGroups(condition, alias string) ([][]string, bool) {
	condition = unwrapCondition(condition)
	alternatives := conditionParts(condition, " OR ")
	if len(alternatives) > 1 {
		var tags []string
		for _, part := range alternatives {
			groups, ok := tagOnlyGroups(part, alias)
			if !ok || len(groups) != 1 {
				return nil, false
			}
			tags = append(tags, groups[0]...)
		}
		return [][]string{tags}, true
	}
	terms := conditionParts(condition, " AND ")
	if len(terms) > 1 {
		var groups [][]string
		for _, part := range terms {
			child, ok := tagOnlyGroups(part, alias)
			if !ok {
				return nil, false
			}
			groups = append(groups, child...)
		}
		return groups, true
	}
	left, operator, right, ok := splitComparison(condition)
	if !ok || left != alias+".tags" || operator != containsTag {
		return nil, false
	}
	return [][]string{{unquote(right)}}, true
}
