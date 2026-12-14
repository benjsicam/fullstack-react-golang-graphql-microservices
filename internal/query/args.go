package query

import (
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/gen/proto/commonspb"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/internal/rpcerr"
)

// DefaultPageSize is the page size of findMany when the query gives none.
const DefaultPageSize = 25

// MaxBatchSize is the most values one commons.BatchQuery may carry: as many as the gateway's DataLoaders put in one
// batch.
const MaxBatchSize = 100

// Order is one field to sort by, and its direction.
type Order struct {
	Field string
	Desc  bool
}

// FindMany are the arguments of a page of records: Prisma's where, select and orderBy, the page size, and the cursor
// to page after or before.
type FindMany struct {
	Where   map[string]any
	Select  []string
	OrderBy []Order
	Take    int
	Before  string
	After   string
}

// ParseFindMany turns the commons.Query message into the arguments of findMany, leaving out the empty ones.
func ParseFindMany(q *commonspb.Query) (FindMany, error) {
	where, err := ParseWhere(q.GetWhere())
	if err != nil {
		return FindMany{}, err
	}

	orderBy, err := ParseOrderBy(q.GetOrderBy())
	if err != nil {
		return FindMany{}, err
	}

	return FindMany{
		Where:   where,
		Select:  q.GetSelect(),
		OrderBy: orderBy,
		Take:    int(q.GetTake()),
		Before:  q.GetBefore(),
		After:   q.GetAfter(),
	}, nil
}

// ParseWhere parses a JSON-encoded Prisma where input. Its fields and filters are checked when it is turned into SQL.
func ParseWhere(value string) (map[string]any, error) {
	if value == "" {
		return nil, nil
	}

	var parsed any
	if err := json.Unmarshal([]byte(value), &parsed); err != nil {
		return nil, rpcerr.Invalid("The where argument is not valid JSON.")
	}

	where, ok := parsed.(map[string]any)
	if !ok {
		return nil, rpcerr.Invalid(rpcerr.InvalidWhere)
	}

	return where, nil
}

// ParseOrderBy parses a JSON-encoded Prisma orderBy input: one {"field": "asc" | "desc"} object or a list of them.
func ParseOrderBy(value string) ([]Order, error) {
	if value == "" {
		return nil, nil
	}

	var parsed any
	if err := json.Unmarshal([]byte(value), &parsed); err != nil {
		return nil, rpcerr.Invalid("The orderBy argument is not valid JSON.")
	}

	list, isList := parsed.([]any)
	if !isList {
		list = []any{parsed}
	}

	orders := make([]Order, 0, len(list))

	for _, item := range list {
		object, ok := item.(map[string]any)
		if !ok {
			return nil, rpcerr.Invalid(rpcerr.InvalidOrderBy)
		}

		// As Prisma: one field per object, so that the order of the fields is never ambiguous
		if len(object) != 1 {
			return nil, invalidQuery()
		}

		for field, direction := range object {
			switch direction {
			case "asc":
				orders = append(orders, Order{Field: field})
			case "desc":
				orders = append(orders, Order{Field: field, Desc: true})
			default:
				return nil, invalidQuery()
			}
		}
	}

	return orders, nil
}

// BatchWheres are the where inputs of each findMany of a batch, in the order of the values: where ANDed with field
// equal to the value.
func BatchWheres(field string, values []string, where map[string]any) ([]map[string]any, error) {
	if field == "" {
		return nil, rpcerr.Invalid(rpcerr.FieldRequired)
	}

	if len(values) > MaxBatchSize {
		return nil, rpcerr.Invalid(fmt.Sprintf("A batch takes at most %d values.", MaxBatchSize))
	}

	wheres := make([]map[string]any, len(values))

	for i, value := range values {
		if where == nil {
			wheres[i] = map[string]any{field: value}
		} else {
			wheres[i] = map[string]any{"AND": []any{map[string]any{field: value}, where}}
		}
	}

	return wheres, nil
}

// RequireWhere guards deleteMany: without a filter it would delete every record.
func RequireWhere(where map[string]any) error {
	if len(where) == 0 {
		return rpcerr.Invalid(rpcerr.WhereRequired)
	}

	return nil
}

// EncodeCursor is the cursor of a record: its id, opaque to clients.
func EncodeCursor(id string) string {
	data, _ := json.Marshal(map[string]string{"id": id})

	return base64.RawURLEncoding.EncodeToString(data)
}

// DecodeCursor is the id of a cursor.
func DecodeCursor(cursor string) (string, error) {
	data, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", rpcerr.Invalid(rpcerr.InvalidCursor)
	}

	var decoded struct {
		ID any `json:"id"`
	}

	if err := json.Unmarshal(data, &decoded); err != nil {
		return "", rpcerr.Invalid(rpcerr.InvalidCursor)
	}

	id, ok := decoded.ID.(string)
	if !ok || id == "" {
		return "", rpcerr.Invalid(rpcerr.InvalidCursor)
	}

	return id, nil
}

// IDLookup is the ids of a findMany that only looks records up by id, as the gateway's DataLoaders do: where is
// exactly {"id": {"in": [...]}}, without select, orderBy or cursor, and the page holds every id. Such a call can be
// answered from the cache. False for any other findMany.
func IDLookup(args FindMany) ([]string, bool) {
	if len(args.Select) > 0 || len(args.OrderBy) > 0 || args.Before != "" || args.After != "" || len(args.Where) != 1 {
		return nil, false
	}

	filter, ok := args.Where["id"].(map[string]any)
	if !ok || len(filter) != 1 {
		return nil, false
	}

	list, ok := filter["in"].([]any)
	if !ok {
		return nil, false
	}

	seen := make(map[string]bool, len(list))
	ids := make([]string, 0, len(list))

	for _, item := range list {
		id, ok := item.(string)
		if !ok {
			return nil, false
		}

		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}

	take := args.Take
	if take <= 0 {
		take = DefaultPageSize
	}

	return ids, len(ids) <= take
}
