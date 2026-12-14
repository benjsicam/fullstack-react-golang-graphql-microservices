// Package querybuild builds the Prisma query arguments that the gateway sends to the microservices, in the
// commons.Query message.
package querybuild

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/api-gateway/internal/gqlerr"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/gen/proto/commonspb"
)

// MaxPageSize is the most records one connection field returns. Without first or last, the microservices return 25.
const MaxPageSize = 100

// Connection are the Relay pagination arguments of a connection field.
type Connection struct {
	First  *int
	Last   *int
	Before *string
	After  *string
}

// Search is the filter behind the q argument: a case-insensitive substring match on one field.
func Search(field string, q *string) map[string]any {
	if q == nil || *q == "" {
		return nil
	}

	return map[string]any{field: map[string]any{"contains": *q, "mode": "insensitive"}}
}

// Where combines where inputs with AND, skipping empty ones, and encodes the result for gRPC. Scoping conditions (such
// as the current user's id) stay in force whatever the client's where says.
func Where(conditions ...map[string]any) string {
	present := make([]any, 0, len(conditions))

	for _, condition := range conditions {
		if len(condition) > 0 {
			present = append(present, condition)
		}
	}

	switch len(present) {
	case 0:
		return ""
	case 1:
		return encode(present[0])
	default:
		return encode(map[string]any{"AND": present})
	}
}

// OrderBy encodes an orderBy list for gRPC. Prisma takes one field per object, so [{name: asc, age: desc}] becomes
// [{name: asc}, {age: desc}] (the fields of one object in name order).
func OrderBy(orderBy []map[string]any) string {
	list := []map[string]any{}

	for _, order := range orderBy {
		for _, field := range slices.Sorted(maps.Keys(order)) {
			if direction := order[field]; direction != nil {
				list = append(list, map[string]any{field: direction})
			}
		}
	}

	if len(list) == 0 {
		return ""
	}

	return encode(list)
}

// FindMany are the arguments of a findMany call for a connection field: first records after after, or last records
// before before.
func FindMany(where []map[string]any, orderBy []map[string]any, page Connection) (*commonspb.Query, error) {
	for _, size := range []*int{page.First, page.Last} {
		if size != nil && (*size < 1 || *size > MaxPageSize) {
			return nil, gqlerr.UserInput(gqlerr.PageSizeOutOfRange(MaxPageSize))
		}
	}

	// Pages go one way: forward (first, after) or backward (last, before). A mix would have one of its arguments
	// ignored, so it is refused rather than answered with a page the client did not ask for.
	given := func(cursor *string) bool { return cursor != nil && *cursor != "" }
	if (page.First != nil && page.Last != nil) || (given(page.After) && given(page.Before)) ||
		(page.First != nil && given(page.Before)) || (page.Last != nil && given(page.After)) {
		return nil, gqlerr.UserInput(gqlerr.MixedPaging)
	}

	query := &commonspb.Query{Where: Where(where...), OrderBy: OrderBy(orderBy)}

	switch {
	case page.After != nil && *page.After != "":
		query.After = *page.After
		query.Take = size(page.First)
	case page.Before != nil && *page.Before != "":
		query.Before = *page.Before
		query.Take = size(page.Last)
	case page.Last != nil:
		// The last records: a negative take pages backward from the end
		query.Take = -size(page.Last)
	default:
		query.Take = size(page.First)
	}

	return query, nil
}

// Encode is the JSON of a value, for a where in gRPC.
func Encode(value any) string {
	return encode(value)
}

func size(value *int) int32 {
	if value == nil {
		return 0
	}

	return int32(*value)
}

func encode(value any) string {
	data, _ := json.Marshal(value)

	return string(data)
}
