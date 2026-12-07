package aisdk

import "github.com/signalridge/aisdk-go/spec"

// Pricing defines USD per 1,000,000 tokens for optional offline cost calculation.
type Pricing struct {
	InputPerMillion         float64
	OutputPerMillion        float64
	CachedInputPerMillion   float64
	CacheCreationPerMillion float64
	ReasoningPerMillion     float64 // If 0, reasoning tokens are billed at OutputPerMillion
}

// CostBreakdown contains computed USD costs for a spec.Usage.
type CostBreakdown struct {
	InputCost         float64
	CachedInputCost   float64
	CacheCreationCost float64
	OutputCost        float64
	ReasoningCost     float64
	TotalCost         float64
}

// CalculateCost computes USD cost breakdown from token usage and caller-supplied Pricing.
func CalculateCost(u spec.Usage, p Pricing) CostBreakdown {
	const million = 1_000_000.0

	cachedRead := u.CacheReadTokens
	if cachedRead == 0 {
		cachedRead = u.CachedInputTokens
	}
	uncachedInput := u.InputTokens - cachedRead - u.CacheCreationTokens
	if uncachedInput < 0 {
		uncachedInput = 0
	}

	var reasoningCost float64
	normalOutput := u.OutputTokens
	if u.ReasoningTokens > 0 && p.ReasoningPerMillion > 0 {
		normalOutput = u.OutputTokens - u.ReasoningTokens
		if normalOutput < 0 {
			normalOutput = 0
		}
		reasoningCost = (float64(u.ReasoningTokens) / million) * p.ReasoningPerMillion
	}

	inCost := (float64(uncachedInput) / million) * p.InputPerMillion
	cachedCost := (float64(cachedRead) / million) * p.CachedInputPerMillion
	cacheCreateCost := (float64(u.CacheCreationTokens) / million) * p.CacheCreationPerMillion
	outCost := (float64(normalOutput) / million) * p.OutputPerMillion

	return CostBreakdown{
		InputCost:         inCost,
		CachedInputCost:   cachedCost,
		CacheCreationCost: cacheCreateCost,
		OutputCost:        outCost,
		ReasoningCost:     reasoningCost,
		TotalCost:         inCost + cachedCost + cacheCreateCost + outCost + reasoningCost,
	}
}
