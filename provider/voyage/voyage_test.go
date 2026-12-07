package voyage_test

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/internal/vcr"
	"github.com/signalridge/aisdk-go/provider/voyage"
	"github.com/signalridge/aisdk-go/spec"
)

func TestVoyageRerankAndEmbedVCR(t *testing.T) {
	rec, err := vcr.New(filepath.Join("..", "..", "testdata", "cassettes", "voyage", "rerank_and_embed.json"), vcr.ModeReplay)
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := voyage.New(
		voyage.WithAPIKey("k"),
		voyage.WithHeaders(map[string]string{"X-Test": "1"}),
		voyage.WithRequestHook(func(context.Context, *http.Request) error { return nil }),
		voyage.WithHTTPClient(rec.Client()),
	)
	rm, err := p.RerankingModel("rerank-2.5")
	if err != nil {
		t.Fatalf("RerankingModel: %v", err)
	}
	if rm.SpecVersion() != spec.SpecVersionV4 || p.ProviderID() != "voyage" || rm.Provider() != "voyage.rerank" {
		t.Fatal("unexpected metadata")
	}
	trunc := true
	rr, err := aisdk.RerankStrings(context.Background(), rm, "capital",
		[]string{"Berlin is in Germany.", "Paris is the capital."},
		aisdk.WithTopN(2),
		aisdk.WithRerankProviderOptions(voyage.WithProviderOptions(voyage.RerankOptions{Truncation: &trunc})),
	)
	if err != nil || len(rr.Ranking) != 2 || rr.Ranking[0].Index != 1 || rr.Ranking[0].Document.Text != "Paris is the capital." || rr.Usage.TotalTokens != 42 {
		t.Fatalf("unexpected rerank result: %+v err=%v", rr, err)
	}

	em, err := p.EmbeddingModel("voyage-3.5")
	if err != nil {
		t.Fatalf("EmbeddingModel: %v", err)
	}
	if em.SpecVersion() != spec.SpecVersionV4 || em.MaxEmbeddingsPerCall() != 128 || !em.SupportsParallelCalls() {
		t.Fatal("unexpected embed metadata")
	}
	er, err := aisdk.Embed(context.Background(), em, "hello",
		aisdk.WithEmbedDimensions(2),
		aisdk.WithEmbedTaskType("query"),
		aisdk.WithEmbedTruncate(true),
	)
	if err != nil || len(er.Embedding) != 2 || er.Usage.Tokens != 7 {
		t.Fatalf("unexpected embed result: %+v err=%v", er, err)
	}

	p2 := voyage.New(voyage.WithBaseURL("https://voyage.test"), voyage.WithTokenSource(func(context.Context) (string, error) { return "t", nil }))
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
