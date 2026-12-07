package schema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/signalridge/aisdk-go/spec"
)

// ValidateOptions customizes JSON Schema validation behavior.
type ValidateOptions struct {
	// AllowNullForOptional treats JSON null values on non-required object properties
	// as absent. This accepts outputs from providers (such as OpenAI strict mode) that
	// rewrite optional properties into required nullable fields.
	AllowNullForOptional bool
}

// Validate checks whether instance (a JSON document) conforms to rawSchema.
// It validates types, required fields, properties, additionalProperties, arrays,
// enums, const, numeric/string/array bounds, patterns, $defs/$ref, nullable, and combinators.
func Validate(rawSchema json.RawMessage, instance []byte) error {
	return ValidateWithOptions(rawSchema, instance, ValidateOptions{})
}

// ValidateWithOptions checks whether instance conforms to rawSchema using opts.
func ValidateWithOptions(rawSchema json.RawMessage, instance []byte, opts ValidateOptions) error {
	if len(bytes.TrimSpace(rawSchema)) == 0 {
		return nil
	}
	var root map[string]any
	if err := json.Unmarshal(rawSchema, &root); err != nil {
		return &spec.SchemaValidationError{
			Message: "invalid JSON schema",
			RawJSON: string(rawSchema),
			Cause:   err,
		}
	}

	dec := json.NewDecoder(bytes.NewReader(instance))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return &spec.SchemaValidationError{
			Message: "invalid JSON instance",
			RawJSON: string(instance),
			Cause:   err,
		}
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return &spec.SchemaValidationError{
			Message: "trailing content after JSON value",
			RawJSON: string(instance),
		}
	}

	v := &validator{
		root:                 root,
		raw:                  string(instance),
		allowNullForOptional: opts.AllowNullForOptional,
	}
	return v.validateNode("$", root, val, 0)
}

type validator struct {
	root                 map[string]any
	raw                  string
	allowNullForOptional bool
}

func (v *validator) errAt(path, msg string) error {
	return &spec.SchemaValidationError{
		Path:    path,
		Message: msg,
		RawJSON: v.raw,
	}
}

func (v *validator) validateNode(path string, node map[string]any, val any, depth int) error {
	if depth > 64 {
		return v.errAt(path, "maximum schema recursion depth exceeded")
	}
	if len(node) == 0 {
		return nil
	}

	// OpenAPI 3.0 / Gemini style nullable: true accepts null regardless of type/$ref/enum.
	if nullable, ok := node["nullable"].(bool); ok && nullable && val == nil {
		return nil
	}

	// Resolve $ref first if present.
	if ref, ok := node["$ref"].(string); ok && ref != "" {
		target, err := v.resolveRef(ref)
		if err != nil {
			return v.errAt(path, err.Error())
		}
		if err := v.validateNode(path, target, val, depth+1); err != nil {
			return err
		}
	}

	// Combinators.
	if allOf, ok := node["allOf"].([]any); ok {
		for _, sub := range allOf {
			if subMap, ok := sub.(map[string]any); ok {
				if err := v.validateNode(path, subMap, val, depth+1); err != nil {
					return err
				}
			}
		}
	}
	if anyOf, ok := node["anyOf"].([]any); ok && len(anyOf) > 0 {
		matched := false
		var lastErr error
		for _, sub := range anyOf {
			if subMap, ok := sub.(map[string]any); ok {
				if err := v.validateNode(path, subMap, val, depth+1); err == nil {
					matched = true
					break
				} else {
					lastErr = err
				}
			}
		}
		if !matched {
			if lastErr != nil {
				return lastErr
			}
			return v.errAt(path, "value did not match anyOf schema")
		}
	}
	if oneOf, ok := node["oneOf"].([]any); ok && len(oneOf) > 0 {
		matches := 0
		for _, sub := range oneOf {
			if subMap, ok := sub.(map[string]any); ok {
				if err := v.validateNode(path, subMap, val, depth+1); err == nil {
					matches++
				}
			}
		}
		if matches != 1 {
			return v.errAt(path, fmt.Sprintf("value matched %d oneOf branches, expected 1", matches))
		}
	}

	// const
	if cVal, hasConst := node["const"]; hasConst {
		if !jsonValuesEqual(val, cVal) {
			return v.errAt(path, fmt.Sprintf("expected constant value %v", cVal))
		}
	}

	// enum
	if enumList, ok := node["enum"].([]any); ok && len(enumList) > 0 {
		matched := false
		for _, allowed := range enumList {
			if jsonValuesEqual(val, allowed) {
				matched = true
				break
			}
		}
		if !matched {
			return v.errAt(path, fmt.Sprintf("value %v is not in enum", val))
		}
	}

	// type check (string or array of strings).
	if rawType, hasType := node["type"]; hasType {
		allowedTypes := extractAllowedTypes(rawType)
		if len(allowedTypes) > 0 && !matchesAnyType(val, allowedTypes) {
			return v.errAt(path, fmt.Sprintf("expected type %s, got %s", strings.Join(allowedTypes, "|"), jsonTypeName(val)))
		}
	}

	// If value is null and passed type check above, skip non-null constraints.
	if val == nil {
		return nil
	}

	switch typed := val.(type) {
	case map[string]any:
		return v.validateObject(path, node, typed, depth)
	case []any:
		return v.validateArray(path, node, typed, depth)
	case string:
		return v.validateString(path, node, typed)
	case json.Number:
		return v.validateNumber(path, node, typed)
	}
	return nil
}

func (v *validator) validateObject(path string, node map[string]any, obj map[string]any, depth int) error {
	reqSet := make(map[string]bool)
	if reqRaw, ok := node["required"].([]any); ok {
		for _, r := range reqRaw {
			if name, ok := r.(string); ok {
				reqSet[name] = true
				if _, exists := obj[name]; !exists {
					return v.errAt(path+"."+name, fmt.Sprintf("missing required property %q", name))
				}
			}
		}
	}

	props, _ := node["properties"].(map[string]any)
	for k, propVal := range obj {
		if propSchemaRaw, ok := props[k]; ok {
			if propVal == nil && v.allowNullForOptional && !reqSet[k] {
				continue
			}
			if propSchema, ok := propSchemaRaw.(map[string]any); ok {
				if err := v.validateNode(path+"."+k, propSchema, propVal, depth+1); err != nil {
					return err
				}
			}
			continue
		}
		if addRaw, hasAdd := node["additionalProperties"]; hasAdd {
			switch add := addRaw.(type) {
			case bool:
				if !add {
					return v.errAt(path+"."+k, fmt.Sprintf("unexpected additional property %q", k))
				}
			case map[string]any:
				if err := v.validateNode(path+"."+k, add, propVal, depth+1); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (v *validator) validateArray(path string, node map[string]any, arr []any, depth int) error {
	if minItems, ok := asFloat(node["minItems"]); ok && float64(len(arr)) < minItems {
		return v.errAt(path, fmt.Sprintf("array length %d is less than minItems %v", len(arr), minItems))
	}
	if maxItems, ok := asFloat(node["maxItems"]); ok && float64(len(arr)) > maxItems {
		return v.errAt(path, fmt.Sprintf("array length %d exceeds maxItems %v", len(arr), maxItems))
	}
	if itemSchema, ok := node["items"].(map[string]any); ok {
		for i, item := range arr {
			if err := v.validateNode(fmt.Sprintf("%s[%d]", path, i), itemSchema, item, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func (v *validator) validateString(path string, node map[string]any, s string) error {
	n := utf8.RuneCountInString(s)
	if minLen, ok := asFloat(node["minLength"]); ok && float64(n) < minLen {
		return v.errAt(path, fmt.Sprintf("string length %d is less than minLength %v", n, minLen))
	}
	if maxLen, ok := asFloat(node["maxLength"]); ok && float64(n) > maxLen {
		return v.errAt(path, fmt.Sprintf("string length %d exceeds maxLength %v", n, maxLen))
	}
	if pat, ok := node["pattern"].(string); ok && pat != "" {
		re, err := regexp.Compile(pat)
		if err == nil && !re.MatchString(s) {
			return v.errAt(path, fmt.Sprintf("string %q does not match pattern %q", s, pat))
		}
	}
	return nil
}

func (v *validator) validateNumber(path string, node map[string]any, num json.Number) error {
	f, err := strconv.ParseFloat(string(num), 64)
	if err != nil {
		return v.errAt(path, fmt.Sprintf("invalid number %q", num))
	}
	if minVal, ok := asFloat(node["minimum"]); ok && f < minVal {
		return v.errAt(path, fmt.Sprintf("value %v is less than minimum %v", f, minVal))
	}
	if maxVal, ok := asFloat(node["maximum"]); ok && f > maxVal {
		return v.errAt(path, fmt.Sprintf("value %v exceeds maximum %v", f, maxVal))
	}
	return nil
}

func (v *validator) resolveRef(ref string) (map[string]any, error) {
	if !strings.HasPrefix(ref, "#/") {
		return nil, fmt.Errorf("unsupported $ref %q", ref)
	}
	parts := strings.Split(strings.TrimPrefix(ref, "#/"), "/")
	var cur any = v.root
	for _, p := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("unresolvable $ref %q", ref)
		}
		next, exists := m[p]
		if !exists {
			return nil, fmt.Errorf("unresolvable $ref %q", ref)
		}
		cur = next
	}
	target, ok := cur.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("$ref %q did not resolve to object schema", ref)
	}
	return target, nil
}

func extractAllowedTypes(raw any) []string {
	switch t := raw.(type) {
	case string:
		return []string{t}
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func matchesAnyType(val any, allowed []string) bool {
	for _, t := range allowed {
		if matchesType(val, t) {
			return true
		}
	}
	return false
}

func matchesType(val any, typ string) bool {
	switch typ {
	case "null":
		return val == nil
	case "boolean":
		_, ok := val.(bool)
		return ok
	case "string":
		_, ok := val.(string)
		return ok
	case "array":
		_, ok := val.([]any)
		return ok
	case "object":
		_, ok := val.(map[string]any)
		return ok
	case "number":
		num, ok := val.(json.Number)
		if !ok {
			return false
		}
		f, err := strconv.ParseFloat(string(num), 64)
		return err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	case "integer":
		num, ok := val.(json.Number)
		if !ok {
			return false
		}
		if _, err := strconv.ParseInt(string(num), 10, 64); err == nil {
			return true
		}
		f, err := strconv.ParseFloat(string(num), 64)
		return err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && math.Trunc(f) == f
	default:
		return true
	}
}

func jsonTypeName(val any) string {
	switch v := val.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	case json.Number:
		if _, err := strconv.ParseInt(string(v), 10, 64); err == nil {
			return "integer"
		}
		return "number"
	default:
		return fmt.Sprintf("%T", val)
	}
}

func asFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case json.Number:
		f, err := strconv.ParseFloat(string(x), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func jsonValuesEqual(a, b any) bool {
	fa, okA := asFloat(a)
	fb, okB := asFloat(b)
	if okA && okB {
		return fa == fb
	}
	return reflect.DeepEqual(a, b)
}
