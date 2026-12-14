package main

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"maps"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// FieldType is the kind of value a template's field takes.
type FieldType int

// The kinds of field.
const (
	Text FieldType = iota
	URL
	Minutes
	List
)

// Template is a mail: its subject, and every field it reads, all required. Nothing else reaches the template.
type Template struct {
	Subject string
	Fields  map[string]FieldType
}

// Templates are the mails the service sends, by name (an .html file in templates/). Only these can be sent: the name
// is never used as a path otherwise.
var Templates = map[string]Template{
	"welcome":                {Subject: "Welcome to GraphQL Blog", Fields: map[string]FieldType{"name": Text}},
	"password-changed":       {Subject: "Your password was changed", Fields: map[string]FieldType{"name": Text}},
	"password-reset":         {Subject: "Reset your password", Fields: map[string]FieldType{"name": Text, "resetUrl": URL, "expiresInMinutes": Minutes}},
	"email-changed":          {Subject: "Your email address was changed", Fields: map[string]FieldType{"name": Text}},
	"email-changed-previous": {Subject: "Your email address was changed", Fields: map[string]FieldType{"name": Text}},
	"profile-updated":        {Subject: "Your profile was updated", Fields: map[string]FieldType{"name": Text, "changes": List}},
	"new-comment":            {Subject: "New comment on your post", Fields: map[string]FieldType{"postAuthor": Text, "commentAuthor": Text, "comment": Text, "post": Text}},
}

//go:embed templates/*.html
var templateFiles embed.FS

// Renderer renders the templates, each in the layout.
type Renderer struct {
	templates map[string]*template.Template
}

// NewRenderer parses every template once.
func NewRenderer() (*Renderer, error) {
	functions := template.FuncMap{"join": func(values []any, separator string) string {
		texts := make([]string, len(values))
		for i, value := range values {
			texts[i] = fmt.Sprint(value)
		}

		return strings.Join(texts, separator)
	}}

	renderer := &Renderer{templates: make(map[string]*template.Template, len(Templates))}

	for name := range Templates {
		parsed, err := template.New(name).Funcs(functions).ParseFS(templateFiles, "templates/layout.html", "templates/"+name+".html")
		if err != nil {
			return nil, fmt.Errorf("template %s: %w", name, err)
		}

		renderer.templates[name] = parsed
	}

	return renderer, nil
}

// Render is the HTML of a template with its context and subject.
func (r *Renderer) Render(name string, context map[string]any) (string, error) {
	var html bytes.Buffer

	if err := r.templates[name].ExecuteTemplate(&html, "layout", context); err != nil {
		return "", err
	}

	return html.String(), nil
}

func isText(value any) bool {
	text, ok := value.(string)

	return ok && strings.TrimSpace(text) != ""
}

var validators = map[FieldType]func(any) bool{
	Text: isText,
	URL: func(value any) bool {
		if !isText(value) {
			return false
		}

		// Only links to web pages: a javascript: or data: URL in an email is an attack
		parsed, err := url.Parse(value.(string))

		return err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http") && parsed.Host != ""
	},
	Minutes: func(value any) bool {
		number, ok := value.(float64)

		return ok && number > 0 && number == math.Trunc(number)
	},
	List: func(value any) bool {
		list, ok := value.([]any)
		if !ok || len(list) == 0 {
			return false
		}

		for _, item := range list {
			if !isText(item) {
				return false
			}
		}

		return true
	},
}

// Context is the context of a template: its fields, taken from the data, or the name of the first one missing or
// invalid. Fields the template does not declare are dropped.
func Context(definition Template, data map[string]any) (map[string]any, string) {
	context := make(map[string]any, len(definition.Fields)+1)

	for _, field := range slices.Sorted(maps.Keys(definition.Fields)) {
		value := data[field]
		if !validators[definition.Fields[field]](value) {
			return nil, field
		}

		context[field] = value
	}

	return context, ""
}

var singleAddress = regexp.MustCompile(`^[^\s@,;:<>()\[\]\\"]+@[^\s@,;:<>()\[\]\\"]+\.[^\s@,;:<>()\[\]\\"]+$`)

// IsSingleAddress is whether a recipient is one plain address. A list (commas, semicolons), a display name or a line
// break would let the caller send the mail to more people, or add headers.
func IsSingleAddress(to string) bool {
	return len(to) <= 254 && singleAddress.MatchString(to)
}
