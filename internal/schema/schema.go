package schema

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	timeType       = reflect.TypeFor[time.Time]()
	rawMessageType = reflect.TypeFor[json.RawMessage]()
)

// FromType derives a JSON Schema document from Go type T via reflection.
func FromType[T any]() (json.RawMessage, error) {
	return FromReflectType(reflect.TypeFor[T]())
}

// FromReflectType derives a JSON Schema document from reflect.Type t.
func FromReflectType(t reflect.Type) (json.RawMessage, error) {
	if t == nil {
		return nil, fmt.Errorf("schema: nil type")
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	b := &builder{
		defs:     make(map[string]map[string]any),
		inStack:  make(map[reflect.Type]string),
		usedDefs: make(map[string]bool),
	}
	root, err := b.buildType(t)
	if err != nil {
		return nil, err
	}
	if len(b.usedDefs) > 0 {
		defs := make(map[string]any, len(b.usedDefs))
		for name := range b.usedDefs {
			if def, ok := b.defs[name]; ok {
				defs[name] = cloneMap(def)
			}
		}
		root["$defs"] = defs
	}
	raw, err := json.Marshal(root)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

type builder struct {
	defs     map[string]map[string]any
	inStack  map[reflect.Type]string
	usedDefs map[string]bool
}

func (b *builder) buildType(t reflect.Type) (map[string]any, error) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	if t == timeType {
		return map[string]any{"type": "string", "format": "date-time"}, nil
	}
	if t == rawMessageType {
		return map[string]any{}, nil
	}

	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}, nil
	case reflect.Bool:
		return map[string]any{"type": "boolean"}, nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return map[string]any{"type": "integer"}, nil
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}, nil
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return map[string]any{"type": "string", "contentEncoding": "base64"}, nil
		}
		itemSchema, err := b.buildType(t.Elem())
		if err != nil {
			return nil, err
		}
		return map[string]any{"type": "array", "items": itemSchema}, nil
	case reflect.Array:
		itemSchema, err := b.buildType(t.Elem())
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"type":     "array",
			"items":    itemSchema,
			"minItems": t.Len(),
			"maxItems": t.Len(),
		}, nil
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return nil, fmt.Errorf("schema: map key must be string, got %s", t.Key().Kind())
		}
		valSchema, err := b.buildType(t.Elem())
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"type":                 "object",
			"additionalProperties": valSchema,
		}, nil
	case reflect.Interface:
		return map[string]any{}, nil
	case reflect.Struct:
		return b.buildStruct(t)
	default:
		return nil, fmt.Errorf("schema: unsupported kind %s", t.Kind())
	}
}

func (b *builder) buildStruct(t reflect.Type) (map[string]any, error) {
	if defName, active := b.inStack[t]; active {
		b.usedDefs[defName] = true
		return map[string]any{"$ref": "#/$defs/" + defName}, nil
	}

	defName := t.Name()
	if defName != "" {
		b.inStack[t] = defName
		defer delete(b.inStack, t)
	}

	props := make(map[string]any)
	var required []string

	if err := b.collectStructFields(t, props, &required); err != nil {
		return nil, err
	}

	obj := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		slices.Sort(required)
		required = slices.Compact(required)
		obj["required"] = required
	}
	if defName != "" {
		b.defs[defName] = obj
	}
	return obj, nil
}

func (b *builder) collectStructFields(t reflect.Type, props map[string]any, required *[]string) error {
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}

		// Handle anonymous embedded structs without explicit json name.
		jsonTag := f.Tag.Get("json")
		if jsonTag == "-" {
			continue
		}
		name, omitEmpty := parseJSONTag(jsonTag, f.Name)
		if f.Anonymous && name == f.Name && jsonTag == "" {
			ft := f.Type
			for ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct && ft != timeType {
				if err := b.collectStructFields(ft, props, required); err != nil {
					return err
				}
				continue
			}
		}

		isPtr := f.Type.Kind() == reflect.Pointer
		fieldSchema, err := b.buildType(f.Type)
		if err != nil {
			return fmt.Errorf("field %s: %w", f.Name, err)
		}

		meta := parseSchemaTag(f.Tag.Get("jsonschema"))
		applySchemaTag(fieldSchema, meta)

		if meta.nullable {
			fieldSchema = makeNullable(fieldSchema)
		}

		props[name] = fieldSchema

		isRequired := !omitEmpty && !isPtr
		if meta.forceRequired {
			isRequired = true
		}
		if meta.forceOptional {
			isRequired = false
		}
		if isRequired {
			*required = append(*required, name)
		}
	}
	return nil
}

func parseJSONTag(tag, fallback string) (name string, omitEmpty bool) {
	if tag == "" {
		return fallback, false
	}
	parts := strings.Split(tag, ",")
	if parts[0] != "" {
		name = parts[0]
	} else {
		name = fallback
	}
	for _, opt := range parts[1:] {
		if opt == "omitempty" || opt == "omitzero" {
			omitEmpty = true
		}
	}
	return name, omitEmpty
}

type schemaTagMeta struct {
	description   string
	enums         []string
	format        string
	pattern       string
	defaultVal    string
	hasDefault    bool
	minimum       *float64
	maximum       *float64
	minLength     *int
	maxLength     *int
	minItems      *int
	maxItems      *int
	forceRequired bool
	forceOptional bool
	nullable      bool
}

func parseSchemaTag(tag string) schemaTagMeta {
	var m schemaTagMeta
	if tag == "" {
		return m
	}
	// Split on commas unless inside description=... (simple key=value tokens).
	tokens := splitTagTokens(tag)
	for _, tok := range tokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		switch tok {
		case "required":
			m.forceRequired = true
			continue
		case "optional":
			m.forceOptional = true
			continue
		case "nullable":
			m.nullable = true
			continue
		}
		k, v, ok := strings.Cut(tok, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch k {
		case "description":
			m.description = v
		case "enum":
			if strings.Contains(v, "|") {
				m.enums = append(m.enums, strings.Split(v, "|")...)
			} else {
				m.enums = append(m.enums, v)
			}
		case "format":
			m.format = v
		case "pattern":
			m.pattern = v
		case "default":
			m.defaultVal = v
			m.hasDefault = true
		case "minimum":
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				m.minimum = &f
			}
		case "maximum":
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				m.maximum = &f
			}
		case "minLength":
			if n, err := strconv.Atoi(v); err == nil {
				m.minLength = &n
			}
		case "maxLength":
			if n, err := strconv.Atoi(v); err == nil {
				m.maxLength = &n
			}
		case "minItems":
			if n, err := strconv.Atoi(v); err == nil {
				m.minItems = &n
			}
		case "maxItems":
			if n, err := strconv.Atoi(v); err == nil {
				m.maxItems = &n
			}
		}
	}
	return m
}

func splitTagTokens(tag string) []string {
	var out []string
	var cur strings.Builder
	for i := 0; i < len(tag); i++ {
		if tag[i] == '\\' && i+1 < len(tag) && tag[i+1] == ',' {
			cur.WriteByte(',')
			i++
			continue
		}
		if tag[i] == ',' {
			out = append(out, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteByte(tag[i])
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func applySchemaTag(node map[string]any, m schemaTagMeta) {
	if m.description != "" {
		node["description"] = m.description
	}
	if len(m.enums) > 0 {
		vals := make([]any, len(m.enums))
		typ, _ := node["type"].(string)
		for i, e := range m.enums {
			vals[i] = coerceLiteral(e, typ)
		}
		node["enum"] = vals
	}
	if m.format != "" {
		node["format"] = m.format
	}
	if m.pattern != "" {
		node["pattern"] = m.pattern
	}
	if m.hasDefault {
		typ, _ := node["type"].(string)
		node["default"] = coerceLiteral(m.defaultVal, typ)
	}
	if m.minimum != nil {
		node["minimum"] = *m.minimum
	}
	if m.maximum != nil {
		node["maximum"] = *m.maximum
	}
	if m.minLength != nil {
		node["minLength"] = *m.minLength
	}
	if m.maxLength != nil {
		node["maxLength"] = *m.maxLength
	}
	if m.minItems != nil {
		node["minItems"] = *m.minItems
	}
	if m.maxItems != nil {
		node["maxItems"] = *m.maxItems
	}
}

func coerceLiteral(v, typ string) any {
	switch typ {
	case "integer":
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	case "number":
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	case "boolean":
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return v
}

func makeNullable(node map[string]any) map[string]any {
	if _, hasRef := node["$ref"]; hasRef {
		return map[string]any{
			"anyOf": []any{node, map[string]any{"type": "null"}},
		}
	}
	if typ, ok := node["type"].(string); ok {
		if typ == "null" {
			return node
		}
		cp := cloneMap(node)
		cp["type"] = []any{typ, "null"}
		return cp
	}
	if types, ok := node["type"].([]any); ok {
		for _, t := range types {
			if t == "null" {
				return node
			}
		}
		cp := cloneMap(node)
		cp["type"] = append(slices.Clone(types), "null")
		return cp
	}
	return map[string]any{
		"anyOf": []any{node, map[string]any{"type": "null"}},
	}
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneValue(v)
	}
	return out
}

func cloneValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return cloneMap(x)
	case []any:
		cp := make([]any, len(x))
		for i, item := range x {
			cp[i] = cloneValue(item)
		}
		return cp
	default:
		return v
	}
}
