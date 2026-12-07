package jina_test

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/internal/vcr"
	"github.com/signalridge/aisdk-go/provider/jina"
	"github.com/signalridge/aisdk-go/spec"
)

func TestJinaRerankAndEmbedVCR(t *testing.T) {
	rec, err := vcr.New(filepath.Join("..", "..", "testdata", "cassettes", "jina", "rerank_and_embed.json"), vcr.ModeReplay)
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := jina.New(
		jina.WithAPIKey("k"),
		jina.WithHeaders(map[string]string{"X-Test": "1"}),
		jina.WithRequestHook(func(context.Context, *http.Request) error { return nil }),
		jina.WithHTTPClient(rec.Client()),
	)
	rm, err := p.RerankingModel("jina-reranker-v2-base-multilingual")
	if err != nil {
		t.Fatalf("RerankingModel: %v", err)
	}
	if rm.SpecVersion() != spec.SpecVersionV4 || p.ProviderID() != "jina" || rm.Provider() != "jina.rerank" {
		t.Fatal("unexpected metadata")
	}
	rr, err := aisdk.RerankStrings(context.Background(), rm, "capital", []string{"Carrots are orange.", "Paris is the capital of France."}, aisdk.WithTopN(2))
	if err != nil || len(rr.Ranking) != 2 || rr.Ranking[0].Index != 1 || rr.Usage.TotalTokens != 84 {
		t.Fatalf("unexpected rerank result: %+v err=%v", rr, err)
	}

	em, err := p.EmbeddingModel("jina-embeddings-v3")
	if err != nil {
		t.Fatalf("EmbeddingModel: %v", err)
	}
	if em.SpecVersion() != spec.SpecVersionV4 || em.MaxEmbeddingsPerCall() != 2048 || !em.SupportsParallelCalls() {
		t.Fatal("unexpected embed metadata")
	}
	er, err := aisdk.Embed(context.Background(), em, "hello",
		aisdk.WithEmbedDimensions(2),
		aisdk.WithEmbedTaskType("retrieval.query"),
		aisdk.WithEmbedTruncate(true),
	)
	if err != nil || len(er.Embedding) != 2 || er.Usage.Tokens != 5 {
		t.Fatalf("unexpected embed result: %+v err=%v", er, err)
	}

	p2 := jina.New(jina.WithBaseURL("https://jina.test"), jina.WithTokenSource(func(context.Context) (string, error) { return "t", nil }))
	if _, err := p2.LanguageModel("m"); !errors.Is(err, spec.ErrUnsupportedFeature) {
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
