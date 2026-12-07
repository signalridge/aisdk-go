package cohere_test

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/internal/vcr"
	"github.com/signalridge/aisdk-go/provider/cohere"
	"github.com/signalridge/aisdk-go/spec"
)

func TestCohereRerankVCR(t *testing.T) {
	rec, err := vcr.New(filepath.Join("..", "..", "testdata", "cassettes", "cohere", "rerank.json"), vcr.ModeReplay)
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := cohere.New(
		cohere.WithAPIKey("k"),
		cohere.WithHeaders(map[string]string{"X-Test": "1"}),
		cohere.WithRequestHook(func(context.Context, *http.Request) error { return nil }),
		cohere.WithHTTPClient(rec.Client()),
	)
	rm, err := p.RerankingModel("rerank-v3.5")
	if err != nil {
		t.Fatalf("RerankingModel: %v", err)
	}
	if rm.SpecVersion() != spec.SpecVersionV4 || p.ProviderID() != "cohere" || rm.Provider() != "cohere.rerank" || rm.ModelID() != "rerank-v3.5" {
		t.Fatal("unexpected metadata")
	}

	maxTok := 512
	res, err := aisdk.RerankStrings(context.Background(), rm, "capital of France",
		[]string{"Carrots", "Paris is the capital"},
		aisdk.WithTopN(2),
		aisdk.WithReturnDocuments(true),
		aisdk.WithRerankProviderOptions(cohere.WithProviderOptions(cohere.RerankOptions{MaxTokensPerDoc: &maxTok})),
	)
	if err != nil {
		t.Fatalf("RerankStrings: %v", err)
	}
	if len(res.Ranking) != 2 || res.Ranking[0].Index != 1 || res.Usage.SearchUnits != 1.0 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if spans, ok := res.Ranking[0].ProviderMetadata.Get("cohere", "relevantSpans"); !ok || spans == nil {
		t.Error("expected Cohere relevantSpans metadata")
	}
	if res.RerankedDocuments[0].Text != "Paris is the capital" {
		t.Errorf("expected original doc attached, got %+v", res.RerankedDocuments[0])
	}

	// TokenSource + BaseURL + unsupported modalities
	p2 := cohere.New(cohere.WithBaseURL("https://cohere.test"), cohere.WithTokenSource(func(context.Context) (string, error) { return "t", nil }))
	if _, err := p2.LanguageModel("m"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature")
	}
	if _, err := p2.EmbeddingModel("m"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature")
	}
	if _, err := p2.ImageModel("m"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature")
	}
	if _, err := p2.SpeechModel("m"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature")
	}
	if _, err := p2.TranscriptionModel("m"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature")
	}
}
