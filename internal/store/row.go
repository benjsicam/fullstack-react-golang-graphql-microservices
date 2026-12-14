package store

import (
	"math"

	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/gen/proto/commonspb"
)

// Text is a text field of a row, or "" when it is NULL or absent.
func Text(row Row, name string) string {
	value, _ := row[name].(string)

	return value
}

// OptionalText is a text field of a row, or nil when it is NULL or absent.
func OptionalText(row Row, name string) *string {
	value, ok := row[name].(string)
	if !ok {
		return nil
	}

	return &value
}

// OptionalInt is an integer field of a row, or nil when it is NULL or absent. Cached rows hold numbers as float64.
func OptionalInt(row Row, name string) *int32 {
	var value int32

	switch v := row[name].(type) {
	case int32:
		value = v
	case int64:
		value = int32(v)
	case int:
		value = int32(v)
	case float64:
		value = int32(math.Round(v))
	default:
		return nil
	}

	return &value
}

// Int is an integer field of a row, or 0.
func Int(row Row, name string) int32 {
	if value := OptionalInt(row, name); value != nil {
		return *value
	}

	return 0
}

// OptionalBool is a boolean field of a row, or nil when it is NULL or absent.
func OptionalBool(row Row, name string) *bool {
	value, ok := row[name].(bool)
	if !ok {
		return nil
	}

	return &value
}

// Set adds a field to the data of a create or an update when it is set.
func Set[T any](data map[string]any, name string, value *T) {
	if value != nil {
		data[name] = *value
	}
}

// ProtoPageInfo is the commons.PageInfo message of a page.
func ProtoPageInfo(info PageInfo) *commonspb.PageInfo {
	return &commonspb.PageInfo{
		StartCursor:     info.StartCursor,
		EndCursor:       info.EndCursor,
		HasNextPage:     info.HasNextPage,
		HasPreviousPage: info.HasPreviousPage,
	}
}
