package query

import (
	"math"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/internal/rpcerr"
)

// The filters each type of field takes, as Prisma Client names them.
var filters = map[Type]map[string]bool{
	UUID:     set("equals", "in", "notIn", "lt", "lte", "gt", "gte", "not"),
	String:   set("equals", "in", "notIn", "lt", "lte", "gt", "gte", "contains", "startsWith", "endsWith", "mode", "not"),
	Int:      set("equals", "in", "notIn", "lt", "lte", "gt", "gte", "not"),
	DateTime: set("equals", "in", "notIn", "lt", "lte", "gt", "gte", "not"),
	Bool:     set("equals", "not"),
}

var comparisons = map[string]string{"lt": "<", "lte": "<=", "gt": ">", "gte": ">="}

func set(values ...string) map[string]bool {
	result := make(map[string]bool, len(values))

	for _, value := range values {
		result[value] = true
	}

	return result
}

func invalidQuery() error { return rpcerr.Invalid(rpcerr.InvalidQuery) }

func invalidData() error { return rpcerr.Invalid(rpcerr.InvalidData) }

// Where is the SQL condition of a Prisma where input: AND, OR and NOT of filters on the model's fields. An empty or
// nil where is TRUE. Unknown fields and filters, and values of the wrong type, are INVALID_ARGUMENT.
func (m *Model) Where(args *Args, where map[string]any) (string, error) {
	if len(where) == 0 {
		return "TRUE", nil
	}

	conditions := make([]string, 0, len(where))

	for _, key := range sortedKeys(where) {
		value := where[key]

		var (
			condition string
			err       error
		)

		switch key {
		case "AND":
			condition, err = m.logical(args, value, " AND ", "TRUE", false)
		case "OR":
			if _, isList := value.([]any); !isList {
				return "", invalidQuery()
			}

			condition, err = m.logical(args, value, " OR ", "FALSE", false)
		case "NOT":
			condition, err = m.logical(args, value, " AND ", "TRUE", true)
		default:
			field, ok := m.Field(key)
			if !ok {
				return "", invalidQuery()
			}

			condition, err = fieldCondition(args, field, value)
		}

		if err != nil {
			return "", err
		}

		conditions = append(conditions, condition)
	}

	return and(conditions), nil
}

// AND, OR or NOT of one where input or a list of them. NOT negates each, and ANDs the results.
func (m *Model) logical(args *Args, value any, join, empty string, negate bool) (string, error) {
	var list []any

	switch v := value.(type) {
	case map[string]any:
		list = []any{v}
	case []any:
		list = v
	default:
		return "", invalidQuery()
	}

	if len(list) == 0 {
		return empty, nil
	}

	conditions := make([]string, 0, len(list))

	for _, item := range list {
		where, ok := item.(map[string]any)
		if !ok {
			return "", invalidQuery()
		}

		condition, err := m.Where(args, where)
		if err != nil {
			return "", err
		}

		if negate {
			condition = "NOT (" + condition + ")"
		}

		conditions = append(conditions, condition)
	}

	return "(" + strings.Join(conditions, join) + ")", nil
}

// The condition on one field: a value (equals, or IS NULL), or a filter object.
func fieldCondition(args *Args, field Field, value any) (string, error) {
	filter, isFilter := value.(map[string]any)
	if !isFilter {
		return equals(args, field, value, false)
	}

	mode, err := queryMode(field, filter["mode"])
	if err != nil {
		return "", err
	}

	return filterCondition(args, field, filter, mode)
}

func queryMode(field Field, value any) (bool, error) {
	switch value {
	case nil, "default":
		return false, nil
	case "insensitive":
		if field.Type != String {
			return false, invalidQuery()
		}

		return true, nil
	default:
		return false, invalidQuery()
	}
}

func filterCondition(args *Args, field Field, filter map[string]any, insensitive bool) (string, error) {
	if len(filter) == 0 {
		return "TRUE", nil
	}

	conditions := make([]string, 0, len(filter))

	for _, op := range sortedKeys(filter) {
		if !filters[field.Type][op] {
			return "", invalidQuery()
		}

		value := filter[op]

		var (
			condition string
			err       error
		)

		switch op {
		case "mode":
			continue
		case "equals":
			condition, err = equals(args, field, value, insensitive)
		case "not":
			if nested, ok := value.(map[string]any); ok {
				// A nested filter takes the outer mode, or its own when it sets one
				nestedInsensitive := insensitive

				if mode, set := nested["mode"]; set {
					if nestedInsensitive, err = queryMode(field, mode); err != nil {
						return "", err
					}
				}

				condition, err = filterCondition(args, field, nested, nestedInsensitive)
			} else {
				condition, err = equals(args, field, value, insensitive)
			}

			condition = "NOT (" + condition + ")"
		case "in", "notIn":
			condition, err = in(args, field, value, insensitive, op == "notIn")
		case "lt", "lte", "gt", "gte":
			condition, err = compare(args, field, value, comparisons[op], insensitive)
		case "contains", "startsWith", "endsWith":
			condition, err = like(args, field, value, op, insensitive)
		}

		if err != nil {
			return "", err
		}

		conditions = append(conditions, condition)
	}

	return and(conditions), nil
}

func column(field Field, insensitive bool) string {
	if insensitive {
		return "LOWER(" + Ident(field.Column) + ")"
	}

	return Ident(field.Column)
}

func placeholder(args *Args, value any, insensitive bool) string {
	if insensitive {
		return "LOWER(" + args.Add(value) + ")"
	}

	return args.Add(value)
}

func equals(args *Args, field Field, value any, insensitive bool) (string, error) {
	if value == nil {
		if !field.Nullable {
			return "", invalidQuery()
		}

		return Ident(field.Column) + " IS NULL", nil
	}

	converted, err := convert(field, value)
	if err != nil {
		return "", err
	}

	return column(field, insensitive) + " = " + placeholder(args, converted, insensitive), nil
}

func compare(args *Args, field Field, value any, operator string, insensitive bool) (string, error) {
	converted, err := convert(field, value)
	if err != nil {
		return "", err
	}

	return column(field, insensitive) + " " + operator + " " + placeholder(args, converted, insensitive), nil
}

func in(args *Args, field Field, value any, insensitive, negate bool) (string, error) {
	list, ok := value.([]any)
	if !ok {
		return "", invalidQuery()
	}

	if len(list) == 0 {
		if negate {
			return "TRUE", nil
		}

		return "FALSE", nil
	}

	placeholders := make([]string, len(list))

	for i, item := range list {
		converted, err := convert(field, item)
		if err != nil {
			return "", err
		}

		placeholders[i] = placeholder(args, converted, insensitive)
	}

	condition := column(field, insensitive) + " IN (" + strings.Join(placeholders, ", ") + ")"

	if negate {
		return "NOT " + condition, nil
	}

	return condition, nil
}

func like(args *Args, field Field, value any, op string, insensitive bool) (string, error) {
	text, ok := value.(string)
	if !ok {
		return "", invalidQuery()
	}

	pattern := escapeLike(text)

	switch op {
	case "contains":
		pattern = "%" + pattern + "%"
	case "startsWith":
		pattern += "%"
	case "endsWith":
		pattern = "%" + pattern
	}

	operator := " LIKE "
	if insensitive {
		operator = " ILIKE "
	}

	return Ident(field.Column) + operator + args.Add(pattern) + ` ESCAPE '\'`, nil
}

func escapeLike(text string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text)
}

// The value of a field as the database takes it, or an error if it is not of the field's type.
func convert(field Field, value any) (any, error) {
	switch field.Type {
	case UUID:
		text, ok := value.(string)
		if !ok {
			return nil, invalidQuery()
		}

		id, err := uuid.Parse(text)
		if err != nil {
			return nil, invalidData()
		}

		return id.String(), nil
	case String:
		text, ok := value.(string)
		if !ok {
			return nil, invalidQuery()
		}

		return text, nil
	case Int:
		number, ok := value.(float64)
		if !ok || number != math.Trunc(number) || number < math.MinInt32 || number > math.MaxInt32 {
			return nil, invalidQuery()
		}

		return int32(number), nil
	case Bool:
		flag, ok := value.(bool)
		if !ok {
			return nil, invalidQuery()
		}

		return flag, nil
	case DateTime:
		text, ok := value.(string)
		if !ok {
			return nil, invalidQuery()
		}

		instant, err := time.Parse(time.RFC3339Nano, text)
		if err != nil {
			return nil, invalidQuery()
		}

		return instant, nil
	}

	return nil, invalidQuery()
}

func and(conditions []string) string {
	switch len(conditions) {
	case 0:
		return "TRUE"
	case 1:
		return conditions[0]
	default:
		return "(" + strings.Join(conditions, " AND ") + ")"
	}
}

// The keys in order, so that the same where input always makes the same SQL.
func sortedKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))

	for key := range values {
		keys = append(keys, key)
	}

	sort.Strings(keys)

	return keys
}
