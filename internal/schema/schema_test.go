package schema_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/signalridge/aisdk-go/internal/schema"
)

type EmbeddedMeta struct {
	CreatedAt time.Time `json:"createdAt"`
}

type Node struct {
	Value    string `json:"value"`
	Children []Node `json:"children,omitempty"`
}

type PaperSummary struct {
	EmbeddedMeta
	Title      string            `json:"title" jsonschema:"description=Paper title,minLength=1,maxLength=200"`
	Authors    []string          `json:"authors" jsonschema:"minItems=1"`
	Category   string            `json:"category" jsonschema:"enum=cs.AI|cs.CL|cs.LG"`
	Score      float64           `json:"score" jsonschema:"minimum=0,maximum=10"`
	Year       int               `json:"year,omitempty" jsonschema:"default=2026"`
	Optional   *string           `json:"optional,omitempty"`
	Tags       map[string]string `json:"tags,omitempty"`
	RawPayload []byte            `json:"rawPayload,omitempty"`
	Hidden     string            `json:"-"`
	unexported string
}

func TestFromTypeAndSanitizers(t *testing.T) {
	raw, err := schema.FromType[PaperSummary]()
	if err != nil {
		t.Fatalf("FromType failed: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("invalid schema JSON: %v", err)
	}
	props := obj["properties"].(map[string]any)
	if _, ok := props["Hidden"]; ok {
		t.Error("json:\"-\" field should be excluded")
	}
	if _, ok := props["unexported"]; ok {
		t.Error("unexported field should be excluded")
	}
	if _, ok := props["createdAt"]; !ok {
		t.Error("embedded struct field createdAt missing")
	}

	cat := props["category"].(map[string]any)
	if len(cat["enum"].([]any)) != 3 {
		t.Errorf("expected 3 enum values, got %v", cat["enum"])
	}
	score := props["score"].(map[string]any)
	if score["minimum"].(float64) != 0 || score["maximum"].(float64) != 10 {
		t.Errorf("unexpected score bounds: %v", score)
	}

	// StrictifyOpenAI: every property becomes required, optional becomes nullable, additionalProperties=false.
	oaiRaw, err := schema.StrictifyOpenAI(raw)
	if err != nil {
		t.Fatalf("StrictifyOpenAI failed: %v", err)
	}
	var oai map[string]any
	_ = json.Unmarshal(oaiRaw, &oai)
	if oai["additionalProperties"] != false {
		t.Errorf("OpenAI strict must set additionalProperties=false, got %v", oai["additionalProperties"])
	}
	oaiReq := oai["required"].([]any)
	if len(oaiReq) != len(oai["properties"].(map[string]any)) {
		t.Errorf("OpenAI strict must require all properties: req=%d props=%d", len(oaiReq), len(oai["properties"].(map[string]any)))
	}
	optField := oai["properties"].(map[string]any)["optional"].(map[string]any)
	if types, ok := optField["type"].([]any); !ok || len(types) != 2 {
		t.Errorf("optional field should be nullable in OpenAI strict mode, got %v", optField)
	}

	// StrictifyAnthropic: hoists minimum/maximum/minLength/maxLength into description.
	anthRaw, err := schema.StrictifyAnthropic(raw)
	if err != nil {
		t.Fatalf("StrictifyAnthropic failed: %v", err)
	}
	var anth map[string]any
	_ = json.Unmarshal(anthRaw, &anth)
	anthScore := anth["properties"].(map[string]any)["score"].(map[string]any)
	if _, exists := anthScore["minimum"]; exists {
		t.Error("Anthropic sanitizer should remove minimum")
	}
	if desc, _ := anthScore["description"].(string); !strings.Contains(desc, "minimum=0") {
		t.Errorf("Anthropic sanitizer should hoist constraints into description, got %q", desc)
	}

	// SanitizeGemini: strips additionalProperties bool, converts nullable array type -> nullable: true, inlines $ref.
	gemRaw, err := schema.SanitizeGemini(oaiRaw)
	if err != nil {
		t.Fatalf("SanitizeGemini failed: %v", err)
	}
	var gem map[string]any
	_ = json.Unmarshal(gemRaw, &gem)
	if _, hasAP := gem["additionalProperties"]; hasAP {
		t.Error("Gemini sanitizer should strip boolean additionalProperties")
	}
	gemOpt := gem["properties"].(map[string]any)["optional"].(map[string]any)
	if gemOpt["type"] != "string" || gemOpt["nullable"] != true {
		t.Errorf("expected Gemini nullable string, got %v", gemOpt)
	}
}

func TestRecursiveSchemaAndGeminiCycleGuard(t *testing.T) {
	raw, err := schema.FromType[Node]()
	if err != nil {
		t.Fatalf("FromType[Node] failed: %v", err)
	}
	if !strings.Contains(string(raw), `"$defs"`) || !strings.Contains(string(raw), `"$ref":"#/$defs/Node"`) {
		t.Fatalf("expected $defs and $ref for recursive type, got %s", string(raw))
	}

	gemRaw, err := schema.SanitizeGemini(raw)
	if err != nil {
		t.Fatalf("SanitizeGemini on recursive schema failed: %v", err)
	}
	if strings.Contains(string(gemRaw), `"$ref"`) || strings.Contains(string(gemRaw), `"$defs"`) {
		t.Fatalf("Gemini sanitizer should inline/eliminate $ref and $defs, got %s", string(gemRaw))
	}
}

func TestSanitizeGeminiConstAndAnyOfNull(t *testing.T) {
	input := json.RawMessage(`{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"type": "object",
		"properties": {
			"kind": {"const": "paper"},
			"note": {"anyOf": [{"type": "string"}, {"type": "null"}], "description": "optional note"}
		}
	}`)
	out, err := schema.SanitizeGemini(input)
	if err != nil {
		t.Fatalf("SanitizeGemini failed: %v", err)
	}
	var m map[string]any
	_ = json.Unmarshal(out, &m)
	props := m["properties"].(map[string]any)
	kind := props["kind"].(map[string]any)
	if _, hasConst := kind["const"]; hasConst {
		t.Error("const should be converted to enum")
	}
	if len(kind["enum"].([]any)) != 1 || kind["enum"].([]any)[0] != "paper" {
		t.Errorf("unexpected enum: %v", kind["enum"])
	}
	note := props["note"].(map[string]any)
	if note["type"] != "string" || note["nullable"] != true || note["description"] != "optional note" {
		t.Errorf("unexpected note schema: %v", note)
	}
}

func TestSchemaAdditionalTypesAndErrors(t *testing.T) {
	type Complex struct {
		Arr    [2]int          `json:"arr" jsonschema:"minItems=2,maxItems=2"`
		AnyVal any             `json:"anyVal,omitempty"`
		Raw    json.RawMessage `json:"raw,omitempty"`
		Flag   bool            `json:"flag" jsonschema:"required,default=true"`
		Opt    string          `json:"opt" jsonschema:"optional,nullable,pattern=^[a-z]+$,format=hostname,description=a\\,b"`
		IntEn  int             `json:"intEn" jsonschema:"enum=1|2,default=1"`
		FltEn  float64         `json:"fltEn" jsonschema:"enum=1.5|2.5,default=1.5"`
	}
	raw, err := schema.FromType[Complex]()
	if err != nil {
		t.Fatalf("FromType[Complex] failed: %v", err)
	}
	if _, err := schema.StrictifyOpenAI(raw); err != nil {
		t.Fatalf("StrictifyOpenAI failed: %v", err)
	}
	if _, err := schema.StrictifyAnthropic(raw); err != nil {
		t.Fatalf("StrictifyAnthropic failed: %v", err)
	}
	if _, err := schema.SanitizeGemini(raw); err != nil {
		t.Fatalf("SanitizeGemini failed: %v", err)
	}

	// Error cases
	if _, err := schema.FromReflectType(nil); err == nil {
		t.Error("expected error for nil reflect.Type")
	}
	if _, err := schema.FromType[map[int]string](); err == nil {
		t.Error("expected error for non-string map key")
	}
	if _, err := schema.FromType[chan int](); err == nil {
		t.Error("expected error for chan kind")
	}
	if _, err := schema.StrictifyOpenAI(nil); err == nil {
		t.Error("expected error for empty schema")
	}
	if _, err := schema.StrictifyOpenAI(json.RawMessage(`not json`)); err == nil {
		t.Error("expected error for invalid JSON")
	}
	if _, err := schema.StrictifyOpenAI(json.RawMessage(`null`)); err == nil {
		t.Error("expected error for null schema")
	}
}
