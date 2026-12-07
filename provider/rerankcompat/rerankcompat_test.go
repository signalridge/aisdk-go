package rerankcompat_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/internal/vcr"
	"github.com/signalridge/aisdk-go/provider/rerankcompat"
	"github.com/signalridge/aisdk-go/spec"
)

func TestSiliconFlowBGERerankVCR(t *testing.T) {
	rec, err := vcr.New(filepath.Join("..", "..", "testdata", "cassettes", "rerankcompat", "siliconflow_bge.json"), vcr.ModeReplay)
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := rerankcompat.SiliconFlow(
		rerankcompat.WithAPIKey("k"),
		rerankcompat.WithHeaders(map[string]string{"X-Test": "1"}),
		rerankcompat.WithRequestHook(func(context.Context, *http.Request) error { return nil }),
		rerankcompat.WithHTTPClient(rec.Client()),
	)
	rm, err := p.RerankingModel(rerankcompat.SiliconFlowBGERerankerV2M3)
	if err != nil {
		t.Fatalf("RerankingModel: %v", err)
	}
	if rm.SpecVersion() != spec.SpecVersionV4 || p.ProviderID() != "siliconflow" {
		t.Fatal("unexpected metadata")
	}

	overlap := 40
	res, err := aisdk.RerankStrings(context.Background(), rm, "capital of France",
		[]string{"Carrots are healthy.", "Paris is the capital of France."},
		aisdk.WithTopN(2),
		aisdk.WithMaxChunksPerDoc(512),
		aisdk.WithRerankProviderOptions(rerankcompat.WithProviderOptions(rerankcompat.RerankOptions{
			Instruction:   "Find geographic facts",
			OverlapTokens: &overlap,
		})),
	)
	if err != nil {
		t.Fatalf("RerankStrings: %v", err)
	}
	if len(res.Ranking) != 2 || res.Ranking[0].Index != 1 || res.Ranking[0].Document.Text != "Paris is the capital of France." || res.Usage.TotalTokens != 45 {
		t.Fatalf("unexpected result: %+v", res)
	}

	// Custom generic /v1/rerank with "data[]" + string document + "usage.total_tokens"
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"model":"bge","data":[{"index":0,"relevance_score":0.8,"document":"hello"}],"usage":{"total_tokens":12}}`)),
		}, nil
	})
	pCustom := rerankcompat.New(
		rerankcompat.WithName("tei"),
		rerankcompat.WithBaseURL("http://localhost:8081/v1"),
		rerankcompat.WithPath("/rerank"),
		rerankcompat.WithTokenSource(func(context.Context) (string, error) { return "tok", nil }),
		rerankcompat.WithHTTPClient(&http.Client{Transport: rt}),
	)
	r2, err := aisdk.RerankStrings(context.Background(), pCustom.Reranking("bge"), "q", []string{"hello"})
	if err != nil || len(r2.Ranking) != 1 || r2.Usage.TotalTokens != 12 || r2.Ranking[0].Document.Text != "hello" {
		t.Fatalf("custom rerank failed: %+v err=%v", r2, err)
	}

	// Global preset + unsupported modalities
	pg := rerankcompat.SiliconFlowGlobal(rerankcompat.WithAPIKey("k"))
	if _, err := pg.LanguageModel("m"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature")
	}
	if _, err := pg.EmbeddingModel("m"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature")
	}
	if _, err := pg.ImageModel("m"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature")
	}
	if _, err := pg.SpeechModel("m"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature")
	}
	if _, err := pg.TranscriptionModel("m"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature")
	}
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
