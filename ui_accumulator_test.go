package aisdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/spec"
)

func partsModel(steps ...[]spec.StreamPart) (*mockLanguageModel, *int) {
	stopped := 0
	return &mockLanguageModel{
		provider: "mock",
		modelID:  "m",
		streamFn: func(_ context.Context, step int, _ spec.CallOptions) (*spec.StreamResult, error) {
			parts := steps[min(step, len(steps)-1)]
			seq := func(yield func(spec.StreamPart, error) bool) {
				for _, p := range parts {
					if !yield(p, nil) {
						stopped++
						return
					}
				}
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}, &stopped
}

func TestUIMessageAccumulatorChunks(t *testing.T) {
	acc := aisdk.NewUIMessageAccumulator(nil)
	for _, c := range []aisdk.UIMessageChunk{
		{Type: "start", MessageID: "m1", MessageMetadata: map[string]any{"a": 1}},
		{Type: "start-step"},
		{Type: "reasoning-start", ID: "r1"},
		{Type: "reasoning-delta", ID: "r1", Delta: "think"},
		{Type: "reasoning-end", ID: "r1"},
		{Type: "text-start", ID: "t1"},
		{Type: "text-delta", ID: "t1", Delta: "Hel"},
		{Type: "text-delta", ID: "t1", Delta: "lo"},
		{Type: "text-end", ID: "t1"},
		{Type: "tool-input-start", ToolCallID: "c1", ToolName: "w"},
		{Type: "tool-input-delta", ToolCallID: "c1", InputTextDelta: `{"city":`},
		{Type: "tool-input-available", ToolCallID: "c1", ToolName: "w", Input: json.RawMessage(`{"city":"X"}`)},
		{Type: "tool-output-available", ToolCallID: "c1", Output: json.RawMessage(`{"ok":true}`)},
		{Type: "tool-input-error", ToolCallID: "c2", ToolName: "w", RawInput: "{bad", ErrorText: "bad json"},
		{Type: "tool-input-available", ToolCallID: "c3", ToolName: "w", Input: json.RawMessage(`{}`)},
		{Type: "tool-output-error", ToolCallID: "c3", ErrorText: "boom"},
		{Type: "source-url", SourceID: "s1", URL: "https://e.x", Title: "E"},
		{Type: "file", URL: "data:text/plain;base64,aGk=", MediaType: "text/plain"},
		{Type: "data-note", ID: "d1", Data: map[string]any{"n": 1}},
		{Type: "data-note", ID: "d1", Data: map[string]any{"n": 2}},
		{Type: "data-tmp", ID: "d2", Data: "x", Transient: true},
		{Type: "finish-step"},
		{Type: "finish", FinishReason: spec.FinishReasonStop, MessageMetadata: map[string]any{"b": 2}},
	} {
		acc.Push(c)
	}
	m := acc.Message()
	if m.ID != "m1" || m.Role != spec.RoleAssistant {
		t.Fatalf("id/role: %+v", m)
	}
	if string(m.Metadata) != `{"a":1,"b":2}` {
		t.Fatalf("metadata merge: %s", m.Metadata)
	}
	var types []string
	for _, p := range m.Parts {
		types = append(types, p.Type)
	}
	want := "step-start,reasoning,text,tool-w,tool-w,tool-w,source-url,file,data-note"
	if strings.Join(types, ",") != want {
		t.Fatalf("part types:\n got %v\nwant %s", types, want)
	}
	if m.Parts[1].Text != "think" || m.Parts[1].State != "done" {
		t.Fatalf("reasoning: %+v", m.Parts[1])
	}
	if m.Parts[2].Text != "Hello" || m.Parts[2].State != "done" {
		t.Fatalf("text: %+v", m.Parts[2])
	}
	if p := m.Parts[3]; p.State != "output-available" || string(p.Input) != `{"city":"X"}` || string(p.Output) != `{"ok":true}` || p.ToolCallID != "c1" {
		t.Fatalf("tool ok: %+v", p)
	}
	if p := m.Parts[4]; p.State != "output-error" || p.ErrorText != "bad json" {
		t.Fatalf("tool input error: %+v", p)
	}
	if p := m.Parts[5]; p.State != "output-error" || p.ErrorText != "boom" {
		t.Fatalf("tool output error: %+v", p)
	}
	if p := m.Parts[8]; string(p.Data) != `{"n":2}` {
		t.Fatalf("data part must be replaced by id: %+v", p)
	}
	if acc.FinishReason() != spec.FinishReasonStop {
		t.Fatalf("finish reason: %v", acc.FinishReason())
	}
	if _, err := aisdk.ConvertToModelMessages([]aisdk.UIMessage{m}); err != nil {
		t.Fatalf("accumulated message must convert to model messages: %v", err)
	}
}

func TestUIMessageAccumulatorStreamingToolInputIsPartial(t *testing.T) {
	acc := aisdk.NewUIMessageAccumulator(nil)
	acc.Push(aisdk.UIMessageChunk{Type: "tool-input-start", ToolCallID: "c1", ToolName: "w"})
	acc.Push(aisdk.UIMessageChunk{Type: "tool-input-delta", ToolCallID: "c1", InputTextDelta: `{"city":"To`})
	p := acc.Message().Parts[0]
	if p.State != "input-streaming" || string(p.Input) != `{"city":"To"}` {
		t.Fatalf("partial tool input: %+v input=%s", p, p.Input)
	}
}

func TestOnFinishRebuildsAssistantMessageMultiStep(t *testing.T) {
	type In struct {
		City string `json:"city"`
	}
	tool := aisdk.NewTool("get_weather", "w", func(_ context.Context, in In) (map[string]string, error) {
		return map[string]string{"city": in.City, "weather": "sunny"}, nil
	})
	model, _ := partsModel(
		[]spec.StreamPart{
			{Type: spec.StreamPartReasoningStart, ID: "r1"},
			{Type: spec.StreamPartReasoningDelta, ID: "r1", Delta: "hmm"},
			{Type: spec.StreamPartReasoningEnd, ID: "r1"},
			{Type: spec.StreamPartToolInputStart, ToolCallID: "call_1", ToolName: "get_weather"},
			{Type: spec.StreamPartToolInputDelta, ToolCallID: "call_1", Delta: `{"city":"Tokyo"}`},
			{Type: spec.StreamPartToolCall, ToolCallID: "call_1", ToolName: "get_weather", ToolInput: json.RawMessage(`{"city":"Tokyo"}`)},
			{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonToolCalls},
		},
		[]spec.StreamPart{
			{Type: spec.StreamPartSource, Source: &spec.SourcePart{SourceType: "url", ID: "s1", URL: "https://w.example", Title: "W"}},
			{Type: spec.StreamPartTextStart, ID: "t1"},
			{Type: spec.StreamPartTextDelta, ID: "t1", Delta: "Sunny"},
			{Type: spec.StreamPartTextEnd, ID: "t1"},
			{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonStop},
		},
	)
	stream, err := aisdk.StreamText(context.Background(), model, aisdk.WithPrompt("w?"), aisdk.WithTools(tool), aisdk.WithMaxSteps(3))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()

	var evs []aisdk.UIFinishEvent
	var sb strings.Builder
	err = stream.WriteUIMessageStream(&sb,
		aisdk.WithUIMessageID("asst-1"),
		aisdk.WithUISendSources(true),
		aisdk.WithUIOriginalMessages([]aisdk.UIMessage{{ID: "u1", Role: spec.RoleUser, Parts: []aisdk.UIMessagePart{{Type: "text", Text: "w?"}}}}),
		aisdk.WithUIOnFinish(func(ev aisdk.UIFinishEvent) { evs = append(evs, ev) }),
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 {
		t.Fatalf("onFinish called %d times", len(evs))
	}
	ev := evs[0]
	if ev.IsAborted || ev.Err != nil || ev.FinishReason != spec.FinishReasonStop {
		t.Fatalf("event: %+v", ev)
	}
	m := ev.ResponseMessage
	if m.ID != "asst-1" || m.Role != spec.RoleAssistant {
		t.Fatalf("response message: %+v", m)
	}
	var types []string
	for _, p := range m.Parts {
		types = append(types, p.Type)
	}
	if got, want := strings.Join(types, ","), "step-start,reasoning,tool-get_weather,step-start,source-url,text"; got != want {
		t.Fatalf("parts:\n got %s\nwant %s", got, want)
	}
	tp := m.Parts[2]
	if tp.State != "output-available" || !strings.Contains(string(tp.Output), "sunny") || string(tp.Input) != `{"city":"Tokyo"}` {
		t.Fatalf("tool part: %+v out=%s", tp, tp.Output)
	}
	if m.Parts[5].Text != "Sunny" {
		t.Fatalf("text: %+v", m.Parts[5])
	}
	if len(ev.Messages) != 2 || ev.Messages[0].ID != "u1" || ev.Messages[1].ID != "asst-1" {
		t.Fatalf("messages: %+v", ev.Messages)
	}
	if _, err := aisdk.ConvertToModelMessages(ev.Messages); err != nil {
		t.Fatalf("convert: %v", err)
	}
}

func TestOnFinishContinuesLastAssistantMessage(t *testing.T) {
	model, _ := partsModel([]spec.StreamPart{
		{Type: spec.StreamPartTextStart, ID: "t2"},
		{Type: spec.StreamPartTextDelta, ID: "t2", Delta: "more"},
		{Type: spec.StreamPartTextEnd, ID: "t2"},
		{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonStop},
	})
	stream, err := aisdk.StreamText(context.Background(), model, aisdk.WithPrompt("go on"))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	orig := []aisdk.UIMessage{
		{ID: "u1", Role: spec.RoleUser, Parts: []aisdk.UIMessagePart{{Type: "text", Text: "hi"}}},
		{ID: "a1", Role: spec.RoleAssistant, Parts: []aisdk.UIMessagePart{{Type: "text", Text: "first", State: "done"}}},
	}
	var ev aisdk.UIFinishEvent
	if err := stream.WriteUIMessageStream(io.Discard,
		aisdk.WithUIOriginalMessages(orig),
		aisdk.WithUIOnFinish(func(e aisdk.UIFinishEvent) { ev = e }),
	); err != nil {
		t.Fatal(err)
	}
	if ev.ResponseMessage.ID != "a1" || len(ev.ResponseMessage.Parts) != 3 || len(ev.Messages) != 2 {
		t.Fatalf("continuation: %+v", ev)
	}
	if len(orig[1].Parts) != 1 {
		t.Fatal("original messages must not be mutated")
	}
}

func TestOnFinishReportsStreamError(t *testing.T) {
	boom := errors.New("provider exploded")
	m := &mockLanguageModel{
		provider: "mock", modelID: "m",
		streamFn: func(context.Context, int, spec.CallOptions) (*spec.StreamResult, error) {
			seq := func(yield func(spec.StreamPart, error) bool) {
				if !yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t1", Delta: "part"}, nil) {
					return
				}
				yield(spec.StreamPart{}, boom)
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}
	stream, err := aisdk.StreamText(context.Background(), m, aisdk.WithPrompt("x"))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var ev aisdk.UIFinishEvent
	n := 0
	if err := stream.WriteUIMessageStream(io.Discard, aisdk.WithUIOnFinish(func(e aisdk.UIFinishEvent) { ev = e; n++ })); err != nil {
		t.Fatal(err)
	}
	if n != 1 || !errors.Is(ev.Err, boom) || ev.IsAborted {
		t.Fatalf("event: n=%d %+v", n, ev)
	}
	if tp := ev.ResponseMessage.Parts; len(tp) != 2 || tp[1].Text != "part" || tp[1].State != "done" {
		t.Fatalf("partial message must keep text and close open blocks: %+v", ev.ResponseMessage.Parts)
	}
}

type failingWriter struct {
	n    int
	left int
}

func (f *failingWriter) Write(p []byte) (int, error) {
	if f.left <= 0 {
		return 0, errors.New("client gone")
	}
	f.left--
	return len(p), nil
}

func TestOnFinishAbortedWhenConsumerStopsStopsModelStream(t *testing.T) {
	var parts []spec.StreamPart
	parts = append(parts, spec.StreamPart{Type: spec.StreamPartTextStart, ID: "t1"})
	for range 50 {
		parts = append(parts, spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t1", Delta: "x"})
	}
	parts = append(parts, spec.StreamPart{Type: spec.StreamPartTextEnd, ID: "t1"}, spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonStop})
	model, stopped := partsModel(parts)
	stream, err := aisdk.StreamText(context.Background(), model, aisdk.WithPrompt("x"))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var ev aisdk.UIFinishEvent
	n := 0
	werr := stream.WriteUIMessageStream(&failingWriter{left: 4}, aisdk.WithUIOnFinish(func(e aisdk.UIFinishEvent) { ev = e; n++ }))
	if werr == nil {
		t.Fatal("expected the write error to be returned")
	}
	if n != 1 || !ev.IsAborted {
		t.Fatalf("onFinish must run once with IsAborted: n=%d %+v", n, ev)
	}
	if *stopped != 1 {
		t.Fatalf("model stream must be stopped when the consumer breaks, stopped=%d", *stopped)
	}
	if tp := ev.ResponseMessage.Parts; len(tp) < 2 || !strings.HasPrefix(tp[1].Text, "x") {
		t.Fatalf("partial message expected: %+v", ev.ResponseMessage.Parts)
	}
}

func TestOnFinishAbortChunk(t *testing.T) {
	acc := aisdk.NewUIMessageAccumulator(nil)
	acc.Push(aisdk.UIMessageChunk{Type: "text-start", ID: "t"})
	acc.Push(aisdk.UIMessageChunk{Type: "abort", Reason: "user"})
	if !acc.Aborted() {
		t.Fatal("abort chunk must mark the accumulator aborted")
	}
}
