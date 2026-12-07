package spec

// EmbedOptions carries parameters for EmbeddingModel.DoEmbed.
type EmbedOptions struct {
	Values          []string
	Dimensions      *int
	Truncate        *bool
	TaskType        string
	Headers         map[string]string
	ProviderOptions ProviderOptions
}

// EmbedUsage records token consumption for embedding calls.
type EmbedUsage struct {
	Tokens int `json:"tokens"`
}

// EmbedResult is returned by EmbeddingModel.DoEmbed.
type EmbedResult struct {
	Embeddings       [][]float64      `json:"embeddings"`
	Usage            EmbedUsage       `json:"usage"`
	Warnings         []Warning        `json:"warnings,omitempty"`
	Response         ResponseMetadata `json:"response,omitempty"`
	ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
}

// Float32 converts Embeddings into float32 slices for vector databases expecting float32.
func (r *EmbedResult) Float32() [][]float32 {
	if r == nil {
		return nil
	}
	out := make([][]float32, len(r.Embeddings))
	for i, vec := range r.Embeddings {
		f32 := make([]float32, len(vec))
		for j, v := range vec {
			f32[j] = float32(v)
		}
		out[i] = f32
	}
	return out
}
