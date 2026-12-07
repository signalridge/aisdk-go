package spec

import "encoding/json"

// RerankDocument represents a candidate document (plain text or structured JSON).
type RerankDocument struct {
	Text string          `json:"text,omitempty"`
	JSON json.RawMessage `json:"json,omitempty"`
}

// String returns the text representation of the document.
func (d RerankDocument) String() string {
	if d.Text != "" {
		return d.Text
	}
	if len(d.JSON) > 0 {
		return string(d.JSON)
	}
	return ""
}

// RerankOptions carries parameters for RerankingModel.DoRerank.
type RerankOptions struct {
	Query           string
	Documents       []RerankDocument
	TopN            *int
	ReturnDocuments bool
	MaxChunksPerDoc *int
	Headers         map[string]string
	ProviderOptions ProviderOptions
}

// RankedResult represents a single scored document in descending relevance order.
type RankedResult struct {
	Index            int              `json:"index"`
	RelevanceScore   float64          `json:"relevanceScore"`
	Document         *RerankDocument  `json:"document,omitempty"`
	ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
}

// RerankUsage records billing/token metrics for rerank calls.
type RerankUsage struct {
	TotalTokens int     `json:"totalTokens,omitempty"`
	SearchUnits float64 `json:"searchUnits,omitempty"`
}

// RerankResult is returned by RerankingModel.DoRerank.
type RerankResult struct {
	Ranking          []RankedResult   `json:"ranking"`
	Usage            RerankUsage      `json:"usage"`
	Warnings         []Warning        `json:"warnings,omitempty"`
	Response         ResponseMetadata `json:"response,omitempty"`
	ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
}
