package aisdk_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/internal/httpx"
	"github.com/signalridge/aisdk-go/spec"
)

// TestInvalidAndValidToolCallsContinueLoop verifies that when a step emits both
// a valid tool call and an invalid (malformed JSON) tool call, both receive
// ToolResultPart entries (the invalid one as an error) so no dangling
// tool_call_id is sent on step 2, and the loop continues in both GenerateText and StreamText.
func TestInvalidAndValidToolCallsContinueLoop(t *testing.T) {
	type In struct {
		City string `json:"city"`
	}
	weatherTool := aisdk.NewTool("get_weather", "weather", func(_ context.Context, in In) (string, error) {
		return "sunny in " + in.City, nil
	})

	var step2Messages []spec.Message
	model := &mockLanguageModel{
		provider: "mock",
		modelID:  "m1",
		genFn: func(_ context.Context, idx int, opts spec.CallOptions) (*spec.GenerateResult, error) {
			if idx == 0 {
				return &spec.GenerateResult{
					Content: spec.ContentParts{
						spec.ToolCallPart{ToolCallID: "call_a", ToolName: "get_weather", Input: json.RawMessage(`{"city":"Tokyo"}`)},
						spec.ToolCallPart{ToolCallID: "call_b", ToolName: "get_weather", Input: json.RawMessage(`{"city":`)},
					},
					FinishReason: spec.FinishReasonToolCalls,
				}, nil
			}
			step2Messages = opts.Prompt
			return &spec.GenerateResult{
				Content:      spec.ContentParts{spec.Text("recovered after invalid call")},
				FinishReason: spec.FinishReasonStop,
			}, nil
		},
		streamFn: func(_ context.Context, idx int, opts spec.CallOptions) (*spec.StreamResult, error) {
			if idx == 0 {
				seq := func(yield func(spec.StreamPart, error) bool) {
					yield(spec.StreamPart{Type: spec.StreamPartToolCall, ToolCallID: "call_a", ToolName: "get_weather", ToolInput: json.RawMessage(`{"city":"Tokyo"}`)}, nil)
					yield(spec.StreamPart{Type: spec.StreamPartToolInputStart, ToolCallID: "call_b", ToolName: "get_weather"}, nil)
					yield(spec.StreamPart{Type: spec.StreamPartToolInputDelta, ToolCallID: "call_b", Delta: `{"city":`}, nil)
					yield(spec.StreamPart{Type: spec.StreamPartToolCall, ToolCallID: "call_b", ToolName: "get_weather", ToolInput: json.RawMessage(`{"city":`)}, nil)
					yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonToolCalls}, nil)
				}
				return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
			}
			step2Messages = opts.Prompt
			seq := func(yield func(spec.StreamPart, error) bool) {
				yield(spec.StreamPart{Type: spec.StreamPartTextStart, ID: "t1"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t1", Delta: "recovered after invalid call"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartTextEnd, ID: "t1"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonStop}, nil)
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}

	assertStep2ToolResults := func(t *testing.T, msgs []spec.Message) {
		t.Helper()
		if len(msgs) < 3 {
			t.Fatalf("expected at least 3 messages on step 2 (user, assistant, tool), got %d", len(msgs))
		}
		toolMsg := msgs[len(msgs)-1]
		if toolMsg.Role != spec.RoleTool {
			t.Fatalf("last step 2 message role=%q, want tool", toolMsg.Role)
		}
		if len(toolMsg.Content) != 2 {
			t.Fatalf("step 2 tool message has %d results, want 2 (no dangling tool_call_id)", len(toolMsg.Content))
		}
		r0 := toolMsg.Content[0].(spec.ToolResultPart)
		r1 := toolMsg.Content[1].(spec.ToolResultPart)
		if r0.ToolCallID != "call_a" || r0.IsError {
			t.Fatalf("result[0] = %+v, want call_a non-error", r0)
		}
		if r1.ToolCallID != "call_b" || !r1.IsError {
			t.Fatalf("result[1] = %+v, want call_b error", r1)
		}
	}

	// 1. GenerateText
	res, err := aisdk.GenerateText(context.Background(), model,
		aisdk.WithPrompt("weather"),
		aisdk.WithTools(weatherTool),
		aisdk.WithMaxSteps(3),
	)
	if err != nil {
		t.Fatalf("GenerateText failed: %v", err)
	}
	if len(res.Steps) != 2 || res.Text != "recovered after invalid call" {
		t.Fatalf("GenerateText did not continue loop: steps=%d text=%q", len(res.Steps), res.Text)
	}
	assertStep2ToolResults(t, step2Messages)

	// 2. StreamText + UI Message Stream
	step2Messages = nil
	model.calls = nil
	st, err := aisdk.StreamText(context.Background(), model,
		aisdk.WithPrompt("weather"),
		aisdk.WithTools(weatherTool),
		aisdk.WithMaxSteps(3),
	)
	if err != nil {
		t.Fatalf("StreamText failed: %v", err)
	}
	var uiBuf bytes.Buffer
	if err := st.WriteUIMessageStream(&uiBuf); err != nil {
		t.Fatalf("WriteUIMessageStream failed: %v", err)
	}
	sRes, err := st.Result()
	if err != nil {
		t.Fatalf("StreamText.Result failed: %v", err)
	}
	if len(sRes.Steps) != 2 || sRes.Text != "recovered after invalid call" {
		t.Fatalf("StreamText did not continue loop: steps=%d text=%q", len(sRes.Steps), sRes.Text)
	}
	assertStep2ToolResults(t, step2Messages)

	uiOut := uiBuf.String()
	if !strings.Contains(uiOut, `"type":"tool-input-available","toolCallId":"call_a"`) {
		t.Fatalf("missing tool-input-available for call_a:\n%s", uiOut)
	}
	if !strings.Contains(uiOut, `"type":"tool-output-available","toolCallId":"call_a"`) {
		t.Fatalf("missing tool-output-available for call_a:\n%s", uiOut)
	}
	if !strings.Contains(uiOut, `"type":"tool-input-error","toolCallId":"call_b"`) {
		t.Fatalf("missing tool-input-error for call_b:\n%s", uiOut)
	}
	if strings.Contains(uiOut, `"type":"tool-output-error","toolCallId":"call_b"`) {
		t.Fatalf("unexpected duplicate tool-output-error for call_b after tool-input-error:\n%s", uiOut)
	}
	if !strings.Contains(uiOut, `"delta":"recovered after invalid call"`) {
		t.Fatalf("missing step 2 text in UI stream:\n%s", uiOut)
	}
	if bunPath, err := exec.LookPath("bun"); err == nil {
		cmd := exec.Command(bunPath, "testdata/conformance/verify_uistream.mjs")
		cmd.Stdin = strings.NewReader(uiOut)
		if out, runErr := cmd.CombinedOutput(); runErr != nil {
			t.Fatalf("bun conformance failed: %s (%v)", string(out), runErr)
		}
	}
}

// TestUnknownToolNameFeedsErrorAndContinuesLoop verifies that an unknown tool
// name (not registered in WithTools) produces a tool-error result fed back to
// the model and continues the loop instead of stopping silently with UI stream
// stuck in input-available.
func TestUnknownToolNameFeedsErrorAndContinuesLoop(t *testing.T) {
	type In struct {
		City string `json:"city"`
	}
	weatherTool := aisdk.NewTool("get_weather", "weather", func(_ context.Context, in In) (string, error) {
		return "sunny in " + in.City, nil
	})

	var step2Msgs []spec.Message
	model := &mockLanguageModel{
		provider: "mock",
		modelID:  "m1",
		genFn: func(_ context.Context, idx int, opts spec.CallOptions) (*spec.GenerateResult, error) {
			if idx == 0 {
				return &spec.GenerateResult{
					Content: spec.ContentParts{
						spec.ToolCallPart{ToolCallID: "call_unk", ToolName: "hallucinated_tool", Input: json.RawMessage(`{"x":1}`)},
					},
					FinishReason: spec.FinishReasonToolCalls,
				}, nil
			}
			step2Msgs = opts.Prompt
			return &spec.GenerateResult{
				Content:      spec.ContentParts{spec.Text("sorry, wrong tool name")},
				FinishReason: spec.FinishReasonStop,
			}, nil
		},
		streamFn: func(_ context.Context, idx int, opts spec.CallOptions) (*spec.StreamResult, error) {
			if idx == 0 {
				seq := func(yield func(spec.StreamPart, error) bool) {
					yield(spec.StreamPart{Type: spec.StreamPartToolInputStart, ToolCallID: "call_unk", ToolName: "hallucinated_tool"}, nil)
					yield(spec.StreamPart{Type: spec.StreamPartToolInputDelta, ToolCallID: "call_unk", Delta: `{"x":1}`}, nil)
					yield(spec.StreamPart{Type: spec.StreamPartToolCall, ToolCallID: "call_unk", ToolName: "hallucinated_tool", ToolInput: json.RawMessage(`{"x":1}`)}, nil)
					yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonToolCalls}, nil)
				}
				return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
			}
			step2Msgs = opts.Prompt
			seq := func(yield func(spec.StreamPart, error) bool) {
				yield(spec.StreamPart{Type: spec.StreamPartTextStart, ID: "t1"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t1", Delta: "sorry, wrong tool name"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartTextEnd, ID: "t1"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonStop}, nil)
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}

	// 1. GenerateText
	res, err := aisdk.GenerateText(context.Background(), model,
		aisdk.WithPrompt("do something"),
		aisdk.WithTools(weatherTool),
		aisdk.WithMaxSteps(3),
	)
	if err != nil {
		t.Fatalf("GenerateText failed: %v", err)
	}
	if len(res.Steps) != 2 || res.Text != "sorry, wrong tool name" {
		t.Fatalf("GenerateText did not continue after unknown tool: steps=%d finish=%q text=%q", len(res.Steps), res.FinishReason, res.Text)
	}
	if len(step2Msgs) < 3 || step2Msgs[len(step2Msgs)-1].Role != spec.RoleTool {
		t.Fatalf("expected tool error message sent to step 2, got %+v", step2Msgs)
	}
	tr := step2Msgs[len(step2Msgs)-1].Content[0].(spec.ToolResultPart)
	if tr.ToolCallID != "call_unk" || !tr.IsError || !strings.Contains(tr.Output.String(), "hallucinated_tool") {
		t.Fatalf("unexpected tool error result: %+v", tr)
	}

	// 2. StreamText + UI stream
	step2Msgs = nil
	model.calls = nil
	st, err := aisdk.StreamText(context.Background(), model,
		aisdk.WithPrompt("do something"),
		aisdk.WithTools(weatherTool),
		aisdk.WithMaxSteps(3),
	)
	if err != nil {
		t.Fatalf("StreamText failed: %v", err)
	}
	var uiBuf bytes.Buffer
	if err := st.WriteUIMessageStream(&uiBuf); err != nil {
		t.Fatalf("WriteUIMessageStream failed: %v", err)
	}
	sRes, err := st.Result()
	if err != nil {
		t.Fatalf("StreamText.Result failed: %v", err)
	}
	if len(sRes.Steps) != 2 || sRes.Text != "sorry, wrong tool name" {
		t.Fatalf("StreamText did not continue after unknown tool: steps=%d text=%q", len(sRes.Steps), sRes.Text)
	}
	uiOut := uiBuf.String()
	if !strings.Contains(uiOut, `"type":"tool-output-error","toolCallId":"call_unk"`) {
		t.Fatalf("UI stream left unknown tool stuck in input-available (missing tool-output-error):\n%s", uiOut)
	}
	if bunPath, err := exec.LookPath("bun"); err == nil {
		cmd := exec.Command(bunPath, "testdata/conformance/verify_uistream.mjs")
		cmd.Stdin = strings.NewReader(uiOut)
		if out, runErr := cmd.CombinedOutput(); runErr != nil {
			t.Fatalf("bun conformance failed: %s (%v)", string(out), runErr)
		}
	}
}

// TestPanickingToolRecoveredIntoToolError verifies that panics inside parallel
// (and sequential) tool goroutines are recovered into ToolResultPart{IsError: true}
// instead of crashing the process.
func TestPanickingToolRecoveredIntoToolError(t *testing.T) {
	panicTool := aisdk.NewTool("boom", "panics", func(_ context.Context, _ struct{}) (string, error) {
		panic("kaboom in tool")
	})
	okTool := aisdk.NewTool("ok", "succeeds", func(_ context.Context, _ struct{}) (string, error) {
		return "fine", nil
	})

	var step2Msgs []spec.Message
	model := &mockLanguageModel{
		provider: "mock",
		modelID:  "m1",
		genFn: func(_ context.Context, idx int, opts spec.CallOptions) (*spec.GenerateResult, error) {
			if idx == 0 {
				return &spec.GenerateResult{
					Content: spec.ContentParts{
						spec.ToolCallPart{ToolCallID: "c_boom", ToolName: "boom", Input: json.RawMessage(`{}`)},
						spec.ToolCallPart{ToolCallID: "c_ok", ToolName: "ok", Input: json.RawMessage(`{}`)},
					},
					FinishReason: spec.FinishReasonToolCalls,
				}, nil
			}
			step2Msgs = opts.Prompt
			return &spec.GenerateResult{
				Content:      spec.ContentParts{spec.Text("recovered from panic")},
				FinishReason: spec.FinishReasonStop,
			}, nil
		},
	}

	res, err := aisdk.GenerateText(context.Background(), model,
		aisdk.WithPrompt("run tools"),
		aisdk.WithTools(panicTool, okTool),
		aisdk.WithToolConcurrency(4),
		aisdk.WithMaxSteps(3),
	)
	if err != nil {
		t.Fatalf("GenerateText failed on panicking tool: %v", err)
	}
	if len(res.Steps) != 2 || res.Text != "recovered from panic" {
		t.Fatalf("unexpected result: steps=%d text=%q", len(res.Steps), res.Text)
	}
	toolMsg := step2Msgs[len(step2Msgs)-1]
	if len(toolMsg.Content) != 2 {
		t.Fatalf("expected 2 tool results, got %d", len(toolMsg.Content))
	}
	r0 := toolMsg.Content[0].(spec.ToolResultPart)
	r1 := toolMsg.Content[1].(spec.ToolResultPart)
	if !r0.IsError || !strings.Contains(r0.Output.String(), "kaboom in tool") {
		t.Fatalf("expected panic error in r0, got %+v", r0)
	}
	if r1.IsError || r1.Output.String() != "fine" {
		t.Fatalf("expected ok result in r1, got %+v", r1)
	}

	// WithAbortOnToolError(true) returns the recovered panic error cleanly.
	model.calls = nil
	_, abortErr := aisdk.GenerateText(context.Background(), model,
		aisdk.WithPrompt("run tools"),
		aisdk.WithTools(panicTool, okTool),
		aisdk.WithToolConcurrency(4),
		aisdk.WithAbortOnToolError(true),
		aisdk.WithMaxSteps(3),
	)
	if abortErr == nil || !strings.Contains(abortErr.Error(), "kaboom in tool") {
		t.Fatalf("expected recovered panic error with WithAbortOnToolError, got %v", abortErr)
	}
}

// TestGenerateObjectSchemaValidationAndTruncation verifies that GenerateObject
// and StreamObject validate output against the JSON Schema (required fields,
// types, constraints) and fail with NoObjectGeneratedError on finish=length or
// invalid/unrepairable output, while still allowing syntactic repairs that yield
// a schema-valid object.
func TestGenerateObjectSchemaValidationAndTruncation(t *testing.T) {
	type Item struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
		Note  string `json:"note,omitempty"`
	}

	makeGenModel := func(text string, fr spec.FinishReason) *mockLanguageModel {
		return &mockLanguageModel{
			provider: "mock",
			modelID:  "m1",
			genFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.GenerateResult, error) {
				return &spec.GenerateResult{
					Content:      spec.ContentParts{spec.Text(text)},
					FinishReason: fr,
				}, nil
			},
		}
	}

	// 1. Truncated JSON with finish=length must fail with NoObjectGeneratedError.
	_, err := aisdk.GenerateObject[Item](context.Background(), makeGenModel(`{"name":"apple"`, spec.FinishReasonLength), aisdk.WithObjectPrompt("item"))
	if !errors.Is(err, spec.ErrNoObjectGenerated) {
		t.Fatalf("truncated finish=length: expected ErrNoObjectGenerated, got %v", err)
	}

	// 2. Even syntactically valid JSON with finish=length must fail with NoObjectGeneratedError.
	_, err = aisdk.GenerateObject[Item](context.Background(), makeGenModel(`{"name":"apple","count":2}`, spec.FinishReasonLength), aisdk.WithObjectPrompt("item"))
	if !errors.Is(err, spec.ErrNoObjectGenerated) {
		t.Fatalf("complete JSON with finish=length: expected ErrNoObjectGenerated, got %v", err)
	}

	// 3. Missing required field ("count") with finish=stop must fail with NoObjectGeneratedError.
	_, err = aisdk.GenerateObject[Item](context.Background(), makeGenModel(`{"name":"apple"}`, spec.FinishReasonStop), aisdk.WithObjectPrompt("item"))
	if !errors.Is(err, spec.ErrNoObjectGenerated) {
		t.Fatalf("missing required field: expected ErrNoObjectGenerated, got %v", err)
	}
	if !errors.Is(err, spec.ErrSchemaValidation) {
		t.Fatalf("missing required field: expected cause ErrSchemaValidation, got %v", err)
	}

	// 4. Type mismatch (float for integer field) must fail schema validation.
	_, err = aisdk.GenerateObject[Item](context.Background(), makeGenModel(`{"name":"apple","count":3.5}`, spec.FinishReasonStop), aisdk.WithObjectPrompt("item"))
	if !errors.Is(err, spec.ErrNoObjectGenerated) {
		t.Fatalf("float for integer field: expected ErrNoObjectGenerated, got %v", err)
	}

	// 5. Syntactic repair (markdown fence + trailing comma) yielding schema-valid object still succeeds.
	okRes, err := aisdk.GenerateObject[Item](context.Background(), makeGenModel("```json\n{\"name\":\"apple\",\"count\":3,}\n```", spec.FinishReasonStop), aisdk.WithObjectPrompt("item"))
	if err != nil || okRes.Object.Name != "apple" || okRes.Object.Count != 3 {
		t.Fatalf("syntactic repair of valid object failed: res=%+v err=%v", okRes, err)
	}

	// 6. StreamObject also rejects finish=length and missing required fields.
	truncStream := &mockLanguageModel{
		provider: "mock",
		modelID:  "m1",
		streamFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.StreamResult, error) {
			seq := func(yield func(spec.StreamPart, error) bool) {
				yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t1", Delta: `{"name":"apple"`}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonLength}, nil)
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}
	so, err := aisdk.StreamObject[Item](context.Background(), truncStream, aisdk.WithObjectPrompt("item"))
	if err != nil {
		t.Fatalf("StreamObject init: %v", err)
	}
	if _, err := so.Object(); !errors.Is(err, spec.ErrNoObjectGenerated) {
		t.Fatalf("StreamObject truncated finish=length: expected ErrNoObjectGenerated, got %v", err)
	}
}

// TestObjectValidationAcceptsStrictOptionalsAndRejectsTruncatedFinishStop verifies that
// GenerateObject and StreamObject accept null values on optional properties (strings,
// slices, structs, recursive next:null) and custom schemas with nullable:true, while
// rejecting cut-off/truncated JSON even when finish=stop.
func TestObjectValidationAcceptsStrictOptionalsAndRejectsTruncatedFinishStop(t *testing.T) {
	type Meta struct {
		Author string `json:"author"`
	}
	type ListNode struct {
		Value int       `json:"value"`
		Next  *ListNode `json:"next,omitempty"`
	}
	type Envelope struct {
		ID      string    `json:"id"`
		Note    string    `json:"note,omitempty"`
		Tags    []string  `json:"tags,omitempty"`
		Meta    *Meta     `json:"meta,omitempty"`
		MetaVal Meta      `json:"metaVal,omitempty"`
		List    *ListNode `json:"list,omitempty"`
	}

	strictPayload := `{"id":"doc-1","note":null,"tags":null,"meta":null,"metaVal":null,"list":{"value":10,"next":{"value":20,"next":null}}}`

	genModel := &mockLanguageModel{
		provider: "openai.chat",
		modelID:  "gpt-4o",
		caps:     spec.ModelCapabilities{NativeJSONSchema: true},
		genFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.GenerateResult, error) {
			return &spec.GenerateResult{
				Content:      spec.ContentParts{spec.Text(strictPayload)},
				FinishReason: spec.FinishReasonStop,
			}, nil
		},
		streamFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.StreamResult, error) {
			seq := func(yield func(spec.StreamPart, error) bool) {
				yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t1", Delta: strictPayload[:30]}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t1", Delta: strictPayload[30:]}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonStop}, nil)
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}

	res, err := aisdk.GenerateObject[Envelope](context.Background(), genModel, aisdk.WithObjectPrompt("extract"))
	if err != nil {
		t.Fatalf("GenerateObject failed on OpenAI strict nullable optionals: %v", err)
	}
	if res.Object.ID != "doc-1" || res.Object.Note != "" || res.Object.Tags != nil || res.Object.Meta != nil {
		t.Fatalf("unexpected decoded envelope: %+v", res.Object)
	}
	if res.Object.List == nil || res.Object.List.Value != 10 || res.Object.List.Next == nil || res.Object.List.Next.Value != 20 || res.Object.List.Next.Next != nil {
		t.Fatalf("unexpected decoded recursive list: %+v", res.Object.List)
	}

	so, err := aisdk.StreamObject[Envelope](context.Background(), genModel, aisdk.WithObjectPrompt("extract"))
	if err != nil {
		t.Fatalf("StreamObject init failed: %v", err)
	}
	sRes, err := so.Object()
	if err != nil {
		t.Fatalf("StreamObject failed on OpenAI strict nullable optionals: %v", err)
	}
	if sRes.Object.ID != "doc-1" || sRes.Object.List == nil || sRes.Object.List.Next == nil || sRes.Object.List.Next.Next != nil {
		t.Fatalf("unexpected streamed envelope: %+v", sRes.Object)
	}

	// Custom user schema with OpenAPI/Gemini-style nullable: true on a required field.
	type NullableTarget struct {
		ID       string  `json:"id"`
		Nickname *string `json:"nickname"`
	}
	customSchema := json.RawMessage(`{
		"type": "object",
		"required": ["id", "nickname"],
		"properties": {
			"id": {"type": "string"},
			"nickname": {"type": "string", "nullable": true}
		}
	}`)
	nullableModel := &mockLanguageModel{
		provider: "gemini",
		modelID:  "gemini-2.5-flash",
		caps:     spec.ModelCapabilities{NativeJSONSchema: true},
		genFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.GenerateResult, error) {
			return &spec.GenerateResult{
				Content:      spec.ContentParts{spec.Text(`{"id":"u1","nickname":null}`)},
				FinishReason: spec.FinishReasonStop,
			}, nil
		},
	}
	nRes, err := aisdk.GenerateObject[NullableTarget](context.Background(), nullableModel,
		aisdk.WithObjectPrompt("user"),
		aisdk.WithSchema(customSchema),
	)
	if err != nil || nRes.Object.ID != "u1" || nRes.Object.Nickname != nil {
		t.Fatalf("GenerateObject failed on user schema nullable:true: res=%+v err=%v", nRes, err)
	}

	// Cut-off JSON with finish=stop must fail with NoObjectGeneratedError (repair must not complete truncation).
	type Simple struct {
		Name string `json:"name"`
		Note string `json:"note,omitempty"`
	}
	cutoffs := []string{
		`{"name":"Ada","note":"trun`,
		`{"name":"Ada"`,
		"```json\n{\"name\":\"Ada\",\"note\":\"cut",
	}
	for _, raw := range cutoffs {
		cutModel := &mockLanguageModel{
			provider: "mock",
			modelID:  "m1",
			genFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.GenerateResult, error) {
				return &spec.GenerateResult{
					Content:      spec.ContentParts{spec.Text(raw)},
					FinishReason: spec.FinishReasonStop,
				}, nil
			},
			streamFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.StreamResult, error) {
				seq := func(yield func(spec.StreamPart, error) bool) {
					yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t1", Delta: raw}, nil)
					yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonStop}, nil)
				}
				return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
			},
		}
		if _, err := aisdk.GenerateObject[Simple](context.Background(), cutModel, aisdk.WithObjectPrompt("x")); !errors.Is(err, spec.ErrNoObjectGenerated) {
			t.Fatalf("GenerateObject cut-off finish=stop (%q): expected ErrNoObjectGenerated, got %v", raw, err)
		}
		soCut, err := aisdk.StreamObject[Simple](context.Background(), cutModel, aisdk.WithObjectPrompt("x"))
		if err != nil {
			t.Fatalf("StreamObject init (%q): %v", raw, err)
		}
		if _, err := soCut.Object(); !errors.Is(err, spec.ErrNoObjectGenerated) {
			t.Fatalf("StreamObject cut-off finish=stop (%q): expected ErrNoObjectGenerated, got %v", raw, err)
		}
	}
}

// TestRetryAfterHonouredOnAnyRetryableErrorInclZeroAndMs verifies that
// Retry-After and retry-after-ms headers (including 0) are honoured on ANY
// retryable API error (503, 529, 500, 429), not just 429 with > 0 delay.
func TestRetryAfterHonouredOnAnyRetryableErrorInclZeroAndMs(t *testing.T) {
	var delays []time.Duration
	attempt := 0

	model := &mockLanguageModel{
		provider: "anthropic",
		modelID:  "claude-sonnet-4-5",
		genFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.GenerateResult, error) {
			attempt++
			switch attempt {
			case 1:
				// HTTP 503 with Retry-After: 0
				resp := &http.Response{StatusCode: 503, Header: http.Header{"Retry-After": {"0"}}}
				return nil, httpx.ClassifyHTTPError("anthropic", "m", resp, []byte(`{"error":{"type":"overloaded_error","message":"busy"}}`))
			case 2:
				// HTTP 529 with retry-after-ms: 15
				resp := &http.Response{StatusCode: 529, Header: http.Header{"Retry-After-Ms": {"15"}}}
				return nil, httpx.ClassifyHTTPError("anthropic", "m", resp, []byte(`{"error":{"type":"overloaded_error","message":"overloaded"}}`))
			case 3:
				// HTTP 500 with retry-after-ms: 0
				resp := &http.Response{StatusCode: 500, Header: http.Header{"Retry-After-Ms": {"0"}}}
				return nil, httpx.ClassifyHTTPError("anthropic", "m", resp, []byte(`internal error`))
			default:
				return &spec.GenerateResult{
					Content:      spec.ContentParts{spec.Text("ok")},
					FinishReason: spec.FinishReasonStop,
				}, nil
			}
		},
	}

	policy := aisdk.RetryPolicy{
		MaxRetries:      4,
		InitialDelay:    500 * time.Millisecond,
		MaxDelay:        5 * time.Second,
		Multiplier:      2.0,
		Jitter:          false,
		HonorRetryAfter: true,
		MaxRetryAfter:   60 * time.Second,
		OnRetry: func(ev aisdk.RetryEvent) {
			delays = append(delays, ev.Delay)
		},
	}

	res, err := aisdk.GenerateText(context.Background(), model,
		aisdk.WithPrompt("hi"),
		aisdk.WithRetryPolicy(policy),
	)
	if err != nil || res.Text != "ok" {
		t.Fatalf("GenerateText retry failed: res=%+v err=%v", res, err)
	}
	if len(delays) != 3 {
		t.Fatalf("expected 3 retry delays, got %v", delays)
	}
	if delays[0] != 0 {
		t.Errorf("attempt 1 (503 Retry-After: 0): got delay %s, want 0", delays[0])
	}
	if delays[1] != 15*time.Millisecond {
		t.Errorf("attempt 2 (529 retry-after-ms: 15): got delay %s, want 15ms", delays[1])
	}
	if delays[2] != 0 {
		t.Errorf("attempt 3 (500 retry-after-ms: 0): got delay %s, want 0", delays[2])
	}
}

// TestV4SpecVersionAndIsStepCountAlias verifies upstream ai@7.1.1 V4 naming alignment.
func TestV4SpecVersionAndIsStepCountAlias(t *testing.T) {
	if spec.SpecVersionV4 != "v4" {
		t.Fatalf("SpecVersionV4=%q, want v4", spec.SpecVersionV4)
	}
	condNew := aisdk.IsStepCount(2)
	condOld := aisdk.StepCountIs(2)
	oneStep := make([]aisdk.StepResult, 1)
	twoSteps := make([]aisdk.StepResult, 2)
	if condNew(oneStep) || !condNew(twoSteps) {
		t.Fatal("IsStepCount(2) predicate incorrect")
	}
	if condOld(oneStep) || !condOld(twoSteps) {
		t.Fatal("StepCountIs(2) deprecated alias predicate incorrect")
	}
}
