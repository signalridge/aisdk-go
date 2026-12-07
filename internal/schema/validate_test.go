package schema_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/signalridge/aisdk-go/internal/schema"
	"github.com/signalridge/aisdk-go/spec"
)

func TestValidateConstraintsAndCombinators(t *testing.T) {
	rawSchema := json.RawMessage(`{
		"type": "object",
		"required": ["id", "tags", "status", "score", "node"],
		"additionalProperties": false,
		"properties": {
			"id": {"type": "string", "minLength": 2, "maxLength": 10, "pattern": "^[a-z0-9]+$"},
			"tags": {"type": "array", "minItems": 1, "maxItems": 3, "items": {"type": "string"}},
			"status": {"enum": ["open", "closed"]},
			"kind": {"const": "item"},
			"score": {"type": "integer", "minimum": 0, "maximum": 100},
			"opt": {"type": ["string", "null"]},
			"any": {"anyOf": [{"type": "string"}, {"type": "integer"}]},
			"one": {"oneOf": [{"type": "boolean"}, {"type": "number"}]},
			"all": {"allOf": [{"type": "number", "minimum": 1}, {"maximum": 5}]},
			"node": {"$ref": "#/$defs/Node"}
		},
		"$defs": {
			"Node": {
				"type": "object",
				"required": ["name"],
				"properties": {
					"name": {"type": "string"},
					"child": {"$ref": "#/$defs/Node"}
				}
			}
		}
	}`)

	valid := `{"id":"abc1","tags":["a"],"status":"open","kind":"item","score":42,"opt":null,"any":7,"one":true,"all":3,"node":{"name":"root","child":{"name":"leaf"}}}`
	if err := schema.Validate(rawSchema, []byte(valid)); err != nil {
		t.Fatalf("expected valid payload to pass, got %v", err)
	}

	invalidCases := []struct {
		name string
		body string
	}{
		{"invalid json", `{`},
		{"trailing content", `{} {}`},
		{"missing required", `{"id":"abc1","tags":["a"],"status":"open","score":1}`},
		{"additional property", `{"id":"abc1","tags":["a"],"status":"open","score":1,"node":{"name":"r"},"extra":1}`},
		{"minLength", `{"id":"a","tags":["a"],"status":"open","score":1,"node":{"name":"r"}}`},
		{"maxLength", `{"id":"abcdefghijk","tags":["a"],"status":"open","score":1,"node":{"name":"r"}}`},
		{"pattern", `{"id":"ABC!","tags":["a"],"status":"open","score":1,"node":{"name":"r"}}`},
		{"minItems", `{"id":"abc1","tags":[],"status":"open","score":1,"node":{"name":"r"}}`},
		{"maxItems", `{"id":"abc1","tags":["a","b","c","d"],"status":"open","score":1,"node":{"name":"r"}}`},
		{"array item type", `{"id":"abc1","tags":[1],"status":"open","score":1,"node":{"name":"r"}}`},
		{"enum", `{"id":"abc1","tags":["a"],"status":"pending","score":1,"node":{"name":"r"}}`},
		{"const", `{"id":"abc1","tags":["a"],"status":"open","kind":"other","score":1,"node":{"name":"r"}}`},
		{"integer float", `{"id":"abc1","tags":["a"],"status":"open","score":1.5,"node":{"name":"r"}}`},
		{"minimum", `{"id":"abc1","tags":["a"],"status":"open","score":-1,"node":{"name":"r"}}`},
		{"maximum", `{"id":"abc1","tags":["a"],"status":"open","score":101,"node":{"name":"r"}}`},
		{"nullable wrong type", `{"id":"abc1","tags":["a"],"status":"open","score":1,"opt":5,"node":{"name":"r"}}`},
		{"anyOf fail", `{"id":"abc1","tags":["a"],"status":"open","score":1,"any":true,"node":{"name":"r"}}`},
		{"oneOf fail", `{"id":"abc1","tags":["a"],"status":"open","score":1,"one":"str","node":{"name":"r"}}`},
		{"allOf fail", `{"id":"abc1","tags":["a"],"status":"open","score":1,"all":10,"node":{"name":"r"}}`},
		{"nested $ref required", `{"id":"abc1","tags":["a"],"status":"open","score":1,"node":{"name":"r","child":{}}}`},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			err := schema.Validate(rawSchema, []byte(tc.body))
			if !errors.Is(err, spec.ErrSchemaValidation) {
				t.Fatalf("case %q: expected ErrSchemaValidation, got %v", tc.name, err)
			}
		})
	}
}

func TestValidateNullableKeywordAndAllowNullForOptional(t *testing.T) {
	// User schema with OpenAPI/Gemini-style nullable: true on required properties and $ref.
	nullableSchema := json.RawMessage(`{
		"type": "object",
		"required": ["id", "nickname", "parent"],
		"properties": {
			"id": {"type": "string"},
			"nickname": {"type": "string", "nullable": true},
			"parent": {"$ref": "#/$defs/Parent", "nullable": true}
		},
		"$defs": {
			"Parent": {
				"type": "object",
				"required": ["name"],
				"properties": {"name": {"type": "string"}}
			}
		}
	}`)
	if err := schema.Validate(nullableSchema, []byte(`{"id":"1","nickname":null,"parent":null}`)); err != nil {
		t.Fatalf("nullable:true fields should accept null, got %v", err)
	}
	if err := schema.Validate(nullableSchema, []byte(`{"id":null,"nickname":null,"parent":null}`)); !errors.Is(err, spec.ErrSchemaValidation) {
		t.Fatalf("non-nullable required field must reject null, got %v", err)
	}

	// AllowNullForOptional accepts null for non-required string/slice/struct/recursive $ref
	// while still rejecting null for required non-nullable fields and unknown additionalProperties.
	type Sub struct {
		Label string `json:"label"`
	}
	type RecNode struct {
		Value int      `json:"value"`
		Next  *RecNode `json:"next,omitempty"`
	}
	type Doc struct {
		ID     string   `json:"id"`
		Note   string   `json:"note,omitempty"`
		Tags   []string `json:"tags,omitempty"`
		SubPtr *Sub     `json:"subPtr,omitempty"`
		SubVal Sub      `json:"subVal,omitempty"`
		Head   *RecNode `json:"head,omitempty"`
	}
	docSchema, err := schema.FromType[Doc]()
	if err != nil {
		t.Fatalf("FromType[Doc]: %v", err)
	}
	payload := []byte(`{"id":"a1","note":null,"tags":null,"subPtr":null,"subVal":null,"head":{"value":1,"next":{"value":2,"next":null}}}`)
	// Strict Validate rejects null on non-nullable optional properties.
	if err := schema.Validate(docSchema, payload); !errors.Is(err, spec.ErrSchemaValidation) {
		t.Fatalf("strict Validate should reject null on non-nullable property, got %v", err)
	}
	// AllowNullForOptional accepts null on optional properties and recursive next:null.
	if err := schema.ValidateWithOptions(docSchema, payload, schema.ValidateOptions{AllowNullForOptional: true}); err != nil {
		t.Fatalf("ValidateWithOptions(AllowNullForOptional) rejected valid payload: %v", err)
	}
	// Required non-nullable field still rejects null even with AllowNullForOptional.
	if err := schema.ValidateWithOptions(docSchema, []byte(`{"id":null}`), schema.ValidateOptions{AllowNullForOptional: true}); !errors.Is(err, spec.ErrSchemaValidation) {
		t.Fatalf("required field with null must still fail, got %v", err)
	}
}
