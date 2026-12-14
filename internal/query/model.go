// Package query turns Prisma-style query arguments (where, orderBy, select, cursors), as they travel in the
// commons.Query gRPC message, into PostgreSQL: the gateway passes its GraphQL filters through unchanged, and each
// service checks them against its model.
package query

import (
	"fmt"
	"strings"
)

// Type is the type of a model's field, which says which filters it takes.
type Type int

// The types of fields.
const (
	UUID Type = iota
	String
	Int
	Bool
	DateTime
)

// Field is a field of a model and its column.
type Field struct {
	Name     string
	Column   string
	Type     Type
	Nullable bool
}

// Model is a table and its fields, as the API names them.
type Model struct {
	Schema string
	Table  string
	Fields []Field
	byName map[string]Field
}

// NewModel is a model of a table in a schema.
func NewModel(schema, table string, fields ...Field) *Model {
	model := &Model{Schema: schema, Table: table, Fields: fields, byName: make(map[string]Field, len(fields))}

	for _, field := range fields {
		model.byName[field.Name] = field
	}

	return model
}

// Field is the field of this name, if the model has one.
func (m *Model) Field(name string) (Field, bool) {
	field, ok := m.byName[name]

	return field, ok
}

// QualifiedTable is the table's name, qualified with its schema, for SQL.
func (m *Model) QualifiedTable() string {
	return Ident(m.Schema) + "." + Ident(m.Table)
}

// Columns are the SQL columns of these fields, in order.
func (m *Model) Columns(fields []Field) string {
	columns := make([]string, len(fields))

	for i, field := range fields {
		columns[i] = Ident(field.Column)
	}

	return strings.Join(columns, ", ")
}

// Ident quotes an SQL identifier.
func Ident(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// Args collects the parameters of an SQL statement and hands out their placeholders.
type Args struct {
	Values []any
}

// Add adds a parameter and returns its placeholder.
func (a *Args) Add(value any) string {
	a.Values = append(a.Values, value)

	return fmt.Sprintf("$%d", len(a.Values))
}
