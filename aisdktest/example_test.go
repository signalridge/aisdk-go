package aisdktest_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/aisdktest"
	"github.com/signalridge/aisdk-go/spec"
)

func ExampleMockLanguageModel_generate() {
	model := aisdktest.NewMockLanguageModel(
		aisdktest.WithGenerateText("Hello from MockLanguageModel."),
	)

	res, err := aisdk.GenerateText(context.Background(), model,
		aisdk.WithPrompt("Say hello"),
	)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Text)
	fmt.Println("calls:", len(model.DoGenerateCalls()))
	// Output:
	// Hello from MockLanguageModel.
	// calls: 1
}

func ExampleMockLanguageModel_stream() {
	model := aisdktest.NewMockLanguageModel(
		aisdktest.WithStreamText([]string{"Go ", "tests ", "fast."}),
	)

	stream, err := aisdk.StreamText(context.Background(), model,
		aisdk.WithPrompt("Stream something"),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer stream.Close()

	for delta, err := range stream.TextStream() {
		if err != nil {
			log.Fatal(err)
		}
		fmt.Print(delta)
	}
	fmt.Println()
	// Output:
	// Go tests fast.
}

func ExampleMockLanguageModel_tools() {
	type LookupIn struct {
		Code string `json:"code"`
	}
	type LookupOut struct {
		City string `json:"city"`
	}

	model := aisdktest.NewMockLanguageModel(
		aisdktest.WithGenerateResults(
			aisdktest.ToolCallResult(spec.ToolCallPart{
				ToolCallID: "call-1",
				ToolName:   "lookup_city",
				Input:      json.RawMessage(`{"code":"HND"}`),
			}),
			aisdktest.TextResult("HND serves Tokyo."),
		),
	)

	lookup := aisdk.NewTool("lookup_city", "Look up an airport code", func(_ context.Context, in LookupIn) (LookupOut, error) {
		return LookupOut{City: "Tokyo"}, nil
	})

	res, err := aisdk.GenerateText(context.Background(), model,
		aisdk.WithPrompt("Which city does HND serve?"),
		aisdk.WithTools(lookup),
		aisdk.WithMaxSteps(3),
	)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("steps=%d text=%s\n", len(res.Steps), res.Text)
	// Output:
	// steps=2 text=HND serves Tokyo.
}

func ExampleMockEmbeddingModel() {
	model := aisdktest.NewMockEmbeddingModel(
		aisdktest.WithEmbeddings([][]float64{{0.25, 0.75}}),
	)

	res, err := aisdk.Embed(context.Background(), model, "vector search")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Embedding)
	// Output:
	// [0.25 0.75]
}

func ExampleMockRerankingModel() {
	model := aisdktest.NewMockRerankingModel(
		aisdktest.WithRerankResults(&spec.RerankResult{
			Ranking: []spec.RankedResult{
				{Index: 1, RelevanceScore: 0.92},
				{Index: 0, RelevanceScore: 0.31},
			},
		}),
	)

	res, err := aisdk.RerankStrings(context.Background(), model, "Go streams", []string{"unmatched", "iter.Seq2"})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("top=%d score=%.2f\n", res.Ranking[0].Index, res.Ranking[0].RelevanceScore)
	// Output:
	// top=1 score=0.92
}

func ExampleMockID() {
	nextID := aisdktest.MockID("step-")
	fmt.Println(nextID(), nextID(), nextID())
	// Output:
	// step-0 step-1 step-2
}

func ExampleMockValues() {
	next := aisdktest.MockValues("first", "second")
	fmt.Println(next(), next(), next())
	// Output:
	// first second second
}
