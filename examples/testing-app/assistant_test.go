package testingapp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/signalridge/aisdk-go/aisdktest"
	testingapp "github.com/signalridge/aisdk-go/examples/testing-app"
	"github.com/signalridge/aisdk-go/spec"
)

func TestAssistant_AnswerWithToolLoop(t *testing.T) {
	nextID := aisdktest.MockID("call-")
	model := aisdktest.NewMockLanguageModel(
		aisdktest.WithGenerateResults(
			aisdktest.ToolCallResult(spec.ToolCallPart{
				ToolCallID: nextID(),
				ToolName:   "get_weather",
				Input:      json.RawMessage(`{"city":"Kyoto"}`),
			}),
			aisdktest.TextResult("Pack a light jacket — Kyoto is 18C and sunny."),
		),
	)

	var requestedCities []string
	app := &testingapp.Assistant{
		Model: model,
		Weather: func(_ context.Context, city string) (string, error) {
			requestedCities = append(requestedCities, city)
			return "18C and sunny", nil
		},
	}

	reply, err := app.Answer(context.Background(), "What should I wear in Kyoto?")
	if err != nil {
		t.Fatalf("Answer error: %v", err)
	}
	if !strings.Contains(reply, "18C") {
		t.Fatalf("unexpected reply: %q", reply)
	}
	if len(requestedCities) != 1 || requestedCities[0] != "Kyoto" {
		t.Fatalf("expected Weather lookup for Kyoto, got %v", requestedCities)
	}

	// Assert on the exact CallOptions sent to the model across both steps.
	calls := model.DoGenerateCalls()
	if len(calls) != 2 {
		t.Fatalf("expected 2 model calls, got %d", len(calls))
	}
	if calls[0].Prompt[0].Role != spec.RoleSystem {
		t.Errorf("expected system prompt on call 0, got %q", calls[0].Prompt[0].Role)
	}
	lastMsg := calls[1].Prompt[len(calls[1].Prompt)-1]
	if lastMsg.Role != spec.RoleTool {
		t.Errorf("expected tool result on call 1, got %q", lastMsg.Role)
	}
}

func TestAssistant_StreamSummary(t *testing.T) {
	model := aisdktest.NewMockLanguageModel(
		aisdktest.WithStreamText([]string{"Go ", "streams ", "cleanly."}),
		aisdktest.WithStreamDelays(0, 2*time.Millisecond),
	)
	app := &testingapp.Assistant{Model: model}

	var chunks []string
	full, err := app.StreamSummary(context.Background(), "iter.Seq2", func(delta string) {
		chunks = append(chunks, delta)
	})
	if err != nil {
		t.Fatalf("StreamSummary error: %v", err)
	}
	if full != "Go streams cleanly." || len(chunks) != 3 {
		t.Fatalf("full=%q chunks=%v", full, chunks)
	}
}
