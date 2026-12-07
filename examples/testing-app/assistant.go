// Package testingapp demonstrates how a downstream Go application injects
// spec.LanguageModel (and spec.EmbeddingModel) so business logic can be unit
// tested deterministically with aisdktest without network access or API keys.
package testingapp

import (
	"context"
	"fmt"
	"strings"

	"github.com/signalridge/aisdk-go"
)

// WeatherLookup fetches a forecast string for a city.
type WeatherLookup func(ctx context.Context, city string) (string, error)

// Assistant wraps an aisdk.LanguageModel for application-level queries.
type Assistant struct {
	Model   aisdk.LanguageModel
	Weather WeatherLookup
}

// Answer answers a user question, exposing a typed get_weather tool when
// Weather is configured.
func (a *Assistant) Answer(ctx context.Context, question string) (string, error) {
	opts := []aisdk.CallOption{
		aisdk.WithSystem("You are a concise travel assistant."),
		aisdk.WithPrompt(question),
		aisdk.WithMaxSteps(4),
	}
	if a.Weather != nil {
		type cityIn struct {
			City string `json:"city"`
		}
		type weatherOut struct {
			Forecast string `json:"forecast"`
		}
		weatherTool := aisdk.NewTool("get_weather", "Look up the current forecast for a city.", func(ctx context.Context, in cityIn) (weatherOut, error) {
			f, err := a.Weather(ctx, in.City)
			if err != nil {
				return weatherOut{}, err
			}
			return weatherOut{Forecast: f}, nil
		})
		opts = append(opts, aisdk.WithTools(weatherTool))
	}

	res, err := aisdk.GenerateText(ctx, a.Model, opts...)
	if err != nil {
		return "", fmt.Errorf("assistant answer: %w", err)
	}
	return res.Text, nil
}

// StreamSummary streams a concise summary and invokes onDelta for each text chunk.
func (a *Assistant) StreamSummary(ctx context.Context, topic string, onDelta func(string)) (string, error) {
	st, err := aisdk.StreamText(ctx, a.Model,
		aisdk.WithPrompt("Summarize: "+topic),
	)
	if err != nil {
		return "", err
	}
	defer st.Close()

	var sb strings.Builder
	for delta, sErr := range st.TextStream() {
		if sErr != nil {
			return "", sErr
		}
		sb.WriteString(delta)
		if onDelta != nil {
			onDelta(delta)
		}
	}
	return sb.String(), nil
}
