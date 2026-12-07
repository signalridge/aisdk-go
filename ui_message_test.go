package aisdk_test

import (
	"encoding/json"
	"testing"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/spec"
)

func TestConvertToModelMessages(t *testing.T) {
	rawJSON := `[
		{
			"id": "m0",
			"role": "system",
			"parts": [{"type": "text", "text": "Be helpful"}]
		},
		{
			"id": "m1",
			"role": "user",
			"parts": [
				{"type": "text", "text": "Inspect this"},
				{"type": "file", "mediaType": "image/png", "url": "data:image/png;base64,iVBORw=="},
				{"type": "file", "mediaType": "application/pdf", "filename": "a.pdf", "url": "https://example.com/a.pdf"}
			]
		},
		{
			"id": "m2",
			"role": "assistant",
			"parts": [
				{"type": "step-start"},
				{"type": "reasoning", "text": "need weather"},
				{
					"type": "tool-get_weather",
					"toolCallId": "call_1",
					"state": "output-available",
					"input": {"city": "Tokyo"},
					"output": {"temp": 22}
				},
				{"type": "step-start"},
				{"type": "text", "text": "It is 22C in Tokyo."},
				{"type": "source-url", "sourceId": "s1", "url": "https://example.com", "title": "Example"}
			]
		}
	]`

	var uiMsgs []aisdk.UIMessage
	if err := json.Unmarshal([]byte(rawJSON), &uiMsgs); err != nil {
		t.Fatalf("unmarshal UIMessage failed: %v", err)
	}

	modelMsgs, err := aisdk.ConvertToModelMessages(uiMsgs)
	if err != nil {
		t.Fatalf("ConvertToModelMessages failed: %v", err)
	}

	// Expected sequence: system, user, assistant(step1: reasoning+toolcall), tool(result), assistant(step2: text+source)
	if len(modelMsgs) != 5 {
		t.Fatalf("expected 5 model messages, got %d: %+v", len(modelMsgs), modelMsgs)
	}
	if modelMsgs[0].Role != spec.RoleSystem {
		t.Errorf("msg 0 role=%s", modelMsgs[0].Role)
	}
	if modelMsgs[1].Role != spec.RoleUser || len(modelMsgs[1].Content) != 3 {
		t.Fatalf("msg 1 unexpected: %+v", modelMsgs[1])
	}
	if img, ok := modelMsgs[1].Content[1].(spec.ImagePart); !ok || len(img.Data) == 0 {
		t.Errorf("expected decoded ImagePart bytes, got %+v", modelMsgs[1].Content[1])
	}
	if fp, ok := modelMsgs[1].Content[2].(spec.FilePart); !ok || fp.MediaType != "application/pdf" {
		t.Errorf("expected FilePart PDF, got %+v", modelMsgs[1].Content[2])
	}
	if modelMsgs[2].Role != spec.RoleAssistant || len(modelMsgs[2].Content) != 2 {
		t.Fatalf("msg 2 unexpected: %+v", modelMsgs[2])
	}
	if modelMsgs[3].Role != spec.RoleTool || len(modelMsgs[3].Content) != 1 {
		t.Fatalf("msg 3 unexpected: %+v", modelMsgs[3])
	}
	if modelMsgs[4].Role != spec.RoleAssistant || len(modelMsgs[4].Content) != 2 {
		t.Fatalf("msg 4 unexpected: %+v", modelMsgs[4])
	}

	// Verify reasoning signature/redactedData and providerMetadata survive UIMessage round-trip.
	sigJSON := `[{"id":"m3","role":"assistant","parts":[{"type":"reasoning","text":"deep thought","providerMetadata":{"aisdk":{"signature":"sig_123","redactedData":"red_456"}}}]}]`
	var sigMsgs []aisdk.UIMessage
	if err := json.Unmarshal([]byte(sigJSON), &sigMsgs); err != nil {
		t.Fatalf("unmarshal sigMsg: %v", err)
	}
	conv, err := aisdk.ConvertToModelMessages(sigMsgs)
	if err != nil || len(conv) != 1 {
		t.Fatalf("ConvertToModelMessages sig failed: %+v err=%v", conv, err)
	}
	rp, ok := conv[0].Content[0].(spec.ReasoningPart)
	if !ok || rp.Signature != "sig_123" || rp.RedactedData != "red_456" {
		t.Fatalf("expected signature/redactedData preserved, got %+v", conv[0].Content[0])
	}
}

// TestConvertToModelMessagesCallProviderMetadataAndToolStates verifies that:
// callProviderMetadata (e.g. Gemini thoughtSignature) is preserved on ToolCallPart,
// input-available and approval-requested do not produce dangling tool calls, and
// output-denied / denied approval-responded produce matching error ToolResultParts.
func TestConvertToModelMessagesCallProviderMetadataAndToolStates(t *testing.T) {
	rawJSON := `[
		{
			"id": "m1",
			"role": "assistant",
			"parts": [
				{
					"type": "tool-search",
					"toolCallId": "call_gem",
					"state": "output-available",
					"input": {"q": "golang"},
					"output": {"hits": 3},
					"callProviderMetadata": {"gemini": {"thoughtSignature": "gem_sig_42"}}
				},
				{
					"type": "tool-delete_file",
					"toolCallId": "call_denied",
					"state": "output-denied",
					"input": {"path": "/etc/hosts"},
					"approval": {"id": "apr_1", "approved": false, "reason": "user rejected"}
				},
				{
					"type": "tool-pending_input",
					"toolCallId": "call_in_avail",
					"state": "input-available",
					"input": {"x": 1}
				},
				{
					"type": "tool-wait_approval",
					"toolCallId": "call_wait_apr",
					"state": "approval-requested",
					"input": {"x": 2},
					"approval": {"id": "apr_2"}
				}
			]
		}
	]`

	var uiMsgs []aisdk.UIMessage
	if err := json.Unmarshal([]byte(rawJSON), &uiMsgs); err != nil {
		t.Fatalf("unmarshal UIMessage: %v", err)
	}
	msgs, err := aisdk.ConvertToModelMessages(uiMsgs)
	if err != nil {
		t.Fatalf("ConvertToModelMessages failed: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages (assistant + tool), got %d: %+v", len(msgs), msgs)
	}
	assist := msgs[0]
	toolMsg := msgs[1]
	if assist.Role != spec.RoleAssistant || toolMsg.Role != spec.RoleTool {
		t.Fatalf("unexpected roles: %q, %q", assist.Role, toolMsg.Role)
	}
	// Only call_gem and call_denied should appear; input-available and approval-requested must not dangle.
	if len(assist.Content) != 2 || len(toolMsg.Content) != 2 {
		t.Fatalf("expected 2 tool calls matching 2 tool results, got %d calls and %d results", len(assist.Content), len(toolMsg.Content))
	}

	tc0 := assist.Content[0].(spec.ToolCallPart)
	sig, ok := tc0.ProviderMetadata.Get("gemini", "thoughtSignature")
	if !ok || sig != "gem_sig_42" {
		t.Fatalf("callProviderMetadata lost Gemini thoughtSignature: %+v", tc0.ProviderMetadata)
	}

	tc1 := assist.Content[1].(spec.ToolCallPart)
	tr1 := toolMsg.Content[1].(spec.ToolResultPart)
	if tc1.ToolCallID != "call_denied" || tr1.ToolCallID != "call_denied" || !tr1.IsError {
		t.Fatalf("expected denied tool call + error result, got tc=%+v tr=%+v", tc1, tr1)
	}
	if tr1.Output.String() != "user rejected" {
		t.Fatalf("expected denial reason 'user rejected', got %q", tr1.Output.String())
	}
}
