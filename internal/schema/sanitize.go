package schema

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// StrictifyOpenAI transforms a JSON Schema into OpenAI's strict structured-output
// subset: sets additionalProperties=false on objects, makes every property required
// (converting optional properties to nullable), and strips $schema.
func StrictifyOpenAI(raw json.RawMessage) (json.RawMessage, error) {
	root, err := decodeObject(raw)
	if err != nil {
		return nil, err
	}
	delete(root, "$schema")
	strictifyOpenAINode(root)
	return encodeObject(root)
}

func strictifyOpenAINode(node map[string]any) {
	if node == nil {
		return
	}
	if defs, ok := node["$defs"].(map[string]any); ok {
		for _, v := range defs {
			if sub, ok := v.(map[string]any); ok {
				strictifyOpenAINode(sub)
			}
		}
	}
	if defs, ok := node["definitions"].(map[string]any); ok {
		for _, v := range defs {
			if sub, ok := v.(map[string]any); ok {
				strictifyOpenAINode(sub)
			}
		}
	}

	if isObjectNode(node) {
		if _, hasProps := node["properties"]; hasProps {
			node["additionalProperties"] = false
		} else if _, hasAP := node["additionalProperties"]; !hasAP {
			node["additionalProperties"] = false
		}
		if props, ok := node["properties"].(map[string]any); ok {
			reqSet := stringSet(node["required"])
			allKeys := make([]string, 0, len(props))
			for k, v := range props {
				allKeys = append(allKeys, k)
				sub, ok := v.(map[string]any)
				if !ok {
					continue
				}
				strictifyOpenAINode(sub)
				if !reqSet[k] {
					props[k] = makeNullable(sub)
				}
			}
			slices.Sort(allKeys)
			reqSlice := make([]any, len(allKeys))
			for i, k := range allKeys {
				reqSlice[i] = k
			}
			node["required"] = reqSlice
		}
	}

	if items, ok := node["items"].(map[string]any); ok {
		strictifyOpenAINode(items)
	}
	for _, key := range []string{"anyOf", "oneOf", "allOf"} {
		if arr, ok := node[key].([]any); ok {
			for _, item := range arr {
				if sub, ok := item.(map[string]any); ok {
					strictifyOpenAINode(sub)
				}
			}
		}
	}
}

// StrictifyAnthropic transforms a JSON Schema into Anthropic's structured-output
// subset: sets additionalProperties=false on objects, strips $schema and unsupported
// numeric/length constraint keywords (preserving them in description).
func StrictifyAnthropic(raw json.RawMessage) (json.RawMessage, error) {
	root, err := decodeObject(raw)
	if err != nil {
		return nil, err
	}
	delete(root, "$schema")
	strictifyAnthropicNode(root)
	return encodeObject(root)
}

func strictifyAnthropicNode(node map[string]any) {
	if node == nil {
		return
	}
	if defs, ok := node["$defs"].(map[string]any); ok {
		for _, v := range defs {
			if sub, ok := v.(map[string]any); ok {
				strictifyAnthropicNode(sub)
			}
		}
	}
	if isObjectNode(node) {
		node["additionalProperties"] = false
		if props, ok := node["properties"].(map[string]any); ok {
			for _, v := range props {
				if sub, ok := v.(map[string]any); ok {
					strictifyAnthropicNode(sub)
				}
			}
		}
	}
	if items, ok := node["items"].(map[string]any); ok {
		strictifyAnthropicNode(items)
	}
	for _, key := range []string{"anyOf", "oneOf", "allOf"} {
		if arr, ok := node[key].([]any); ok {
			for _, item := range arr {
				if sub, ok := item.(map[string]any); ok {
					strictifyAnthropicNode(sub)
				}
			}
		}
	}

	// Hoist unsupported constraints into description for Anthropic grammar compatibility.
	var notes []string
	for _, kw := range []string{"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf", "minLength", "maxLength"} {
		if val, ok := node[kw]; ok {
			notes = append(notes, fmt.Sprintf("%s=%v", kw, val))
			delete(node, kw)
		}
	}
	if len(notes) > 0 {
		desc, _ := node["description"].(string)
		suffix := "Constraints: " + strings.Join(notes, ", ")
		if desc == "" {
			node["description"] = suffix
		} else {
			node["description"] = desc + " (" + suffix + ")"
		}
	}
}

// SanitizeGemini transforms a JSON Schema into the Google Gemini responseSchema /
// responseJsonSchema subset: inlines internal $defs/$ref (with cycle guard), strips
// $schema and boolean additionalProperties, converts const -> enum, and normalizes
// nullable union types.
func SanitizeGemini(raw json.RawMessage) (json.RawMessage, error) {
	root, err := decodeObject(raw)
	if err != nil {
		return nil, err
	}

	defs := make(map[string]map[string]any)
	for _, defKey := range []string{"$defs", "definitions"} {
		if m, ok := root[defKey].(map[string]any); ok {
			for k, v := range m {
				if sub, ok := v.(map[string]any); ok {
					defs[k] = sub
				}
			}
		}
	}

	out := sanitizeGeminiNode(root, defs, make(map[string]bool))
	return encodeObject(out)
}

func sanitizeGeminiNode(node map[string]any, defs map[string]map[string]any, visiting map[string]bool) map[string]any {
	if node == nil {
		return nil
	}

	// Inline internal $ref with cycle guard.
	if ref, ok := node["$ref"].(string); ok {
		name := refTargetName(ref)
		if target, found := defs[name]; found {
			if visiting[name] {
				return map[string]any{"type": "object"}
			}
			visiting[name] = true
			inlined := sanitizeGeminiNode(cloneMap(target), defs, visiting)
			delete(visiting, name)
			if desc, ok := node["description"]; ok {
				inlined["description"] = desc
			}
			return inlined
		}
	}

	out := cloneMap(node)
	delete(out, "$schema")
	delete(out, "$defs")
	delete(out, "definitions")
	delete(out, "$id")
	delete(out, "contentEncoding")

	if _, isBool := out["additionalProperties"].(bool); isBool {
		delete(out, "additionalProperties")
	}

	// Convert const to single-value enum.
	if val, hasConst := out["const"]; hasConst {
		delete(out, "const")
		out["enum"] = []any{val}
	}

	// Normalize type: ["string", "null"] -> type: "string", nullable: true.
	if types, ok := out["type"].([]any); ok {
		var nonNull []string
		hasNull := false
		for _, t := range types {
			s, _ := t.(string)
			if s == "null" {
				hasNull = true
			} else if s != "" {
				nonNull = append(nonNull, s)
			}
		}
		if len(nonNull) == 1 {
			out["type"] = nonNull[0]
			if hasNull {
				out["nullable"] = true
			}
		}
	}

	// Normalize anyOf: [<schema>, {"type":"null"}] -> <schema> + nullable: true.
	if anyOf, ok := out["anyOf"].([]any); ok && len(anyOf) == 2 {
		nonNullIdx := -1
		nullCount := 0
		for i, item := range anyOf {
			sub, ok := item.(map[string]any)
			if ok && sub["type"] == "null" && len(sub) == 1 {
				nullCount++
			} else {
				nonNullIdx = i
			}
		}
		if nullCount == 1 && nonNullIdx >= 0 {
			if sub, ok := anyOf[nonNullIdx].(map[string]any); ok {
				merged := sanitizeGeminiNode(sub, defs, visiting)
				merged["nullable"] = true
				if desc, ok := out["description"]; ok {
					merged["description"] = desc
				}
				return merged
			}
		}
	}

	if props, ok := out["properties"].(map[string]any); ok {
		newProps := make(map[string]any, len(props))
		for k, v := range props {
			if sub, ok := v.(map[string]any); ok {
				newProps[k] = sanitizeGeminiNode(sub, defs, visiting)
			} else {
				newProps[k] = v
			}
		}
		out["properties"] = newProps
	}
	if items, ok := out["items"].(map[string]any); ok {
		out["items"] = sanitizeGeminiNode(items, defs, visiting)
	}
	if ap, ok := out["additionalProperties"].(map[string]any); ok {
		out["additionalProperties"] = sanitizeGeminiNode(ap, defs, visiting)
	}
	for _, key := range []string{"anyOf", "oneOf", "allOf"} {
		if arr, ok := out[key].([]any); ok {
			newArr := make([]any, len(arr))
			for i, item := range arr {
				if sub, ok := item.(map[string]any); ok {
					newArr[i] = sanitizeGeminiNode(sub, defs, visiting)
				} else {
					newArr[i] = item
				}
			}
			out[key] = newArr
		}
	}

	return out
}

func refTargetName(ref string) string {
	for _, prefix := range []string{"#/$defs/", "#/definitions/"} {
		if after, ok := strings.CutPrefix(ref, prefix); ok {
			return after
		}
	}
	return ref
}

func isObjectNode(node map[string]any) bool {
	if typ, ok := node["type"].(string); ok && typ == "object" {
		return true
	}
	if types, ok := node["type"].([]any); ok {
		for _, t := range types {
			if t == "object" {
				return true
			}
		}
	}
	_, hasProps := node["properties"]
	return hasProps
}

func stringSet(v any) map[string]bool {
	set := make(map[string]bool)
	switch arr := v.(type) {
	case []any:
		for _, item := range arr {
			if s, ok := item.(string); ok {
				set[s] = true
			}
		}
	case []string:
		for _, s := range arr {
			set[s] = true
		}
	}
	return set
}

func decodeObject(raw json.RawMessage) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("schema: empty schema")
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("schema: invalid JSON schema: %w", err)
	}
	if obj == nil {
		return nil, fmt.Errorf("schema: schema must be a JSON object")
	}
	return obj, nil
}

func encodeObject(obj map[string]any) (json.RawMessage, error) {
	b, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}
