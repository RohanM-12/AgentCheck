package provider

import "strings"

// Price is the list price of a model in USD per million tokens.
type Price struct {
	InputPerMillion  float64
	OutputPerMillion float64
}

// Cost returns the USD cost of the given token usage.
func (p Price) Cost(tokensIn, tokensOut int) float64 {
	return float64(tokensIn)/1e6*p.InputPerMillion + float64(tokensOut)/1e6*p.OutputPerMillion
}

// PriceTable maps model names to prices and resolves prefixed or dated variants.
type PriceTable struct {
	prices map[string]Price
}

// NewPriceTable builds a table keyed by lowercase model name.
func NewPriceTable(entries map[string]Price) *PriceTable {
	prices := make(map[string]Price, len(entries))
	for model, price := range entries {
		prices[normalizeModel(model)] = price
	}
	return &PriceTable{prices: prices}
}

// DefaultPriceTable returns USD list-price estimates for the common hosted models.
// Edit prices when vendors change them; local models are priced by the replay engine.
func DefaultPriceTable() *PriceTable {
	return NewPriceTable(map[string]Price{
		"claude-opus-4-1":   {InputPerMillion: 15, OutputPerMillion: 75},
		"claude-opus-4":     {InputPerMillion: 15, OutputPerMillion: 75},
		"claude-sonnet-4-5": {InputPerMillion: 3, OutputPerMillion: 15},
		"claude-sonnet-4":   {InputPerMillion: 3, OutputPerMillion: 15},
		"claude-haiku-4-5":  {InputPerMillion: 1, OutputPerMillion: 5},
		"claude-3-5-haiku":  {InputPerMillion: 0.80, OutputPerMillion: 4},
		"claude-3-5-sonnet": {InputPerMillion: 3, OutputPerMillion: 15},
		"gpt-4o-mini":       {InputPerMillion: 0.15, OutputPerMillion: 0.60},
		"gpt-4o":            {InputPerMillion: 2.50, OutputPerMillion: 10},
		"gpt-4.1-mini":      {InputPerMillion: 0.40, OutputPerMillion: 1.60},
		"gpt-4.1-nano":      {InputPerMillion: 0.10, OutputPerMillion: 0.40},
		"gpt-4.1":           {InputPerMillion: 2, OutputPerMillion: 8},
		"o4-mini":           {InputPerMillion: 1.10, OutputPerMillion: 4.40},
		"o3-mini":           {InputPerMillion: 1.10, OutputPerMillion: 4.40},
	})
}

// Lookup finds the price for a model, accepting provider prefixes and dated or
// tagged variants of a known model name.
func (t *PriceTable) Lookup(model string) (Price, bool) {
	key := normalizeModel(model)
	if price, ok := t.prices[key]; ok {
		return price, true
	}

	bestName := ""
	var bestPrice Price
	for name, price := range t.prices {
		if !strings.HasPrefix(key, name) {
			continue
		}
		rest := key[len(name):]
		if rest != "" && !strings.ContainsRune("-:@_", rune(rest[0])) {
			continue
		}
		if len(name) > len(bestName) {
			bestName = name
			bestPrice = price
		}
	}
	if bestName == "" {
		return Price{}, false
	}
	return bestPrice, true
}

// Cost returns the USD cost for a model and token counts, reporting whether the
// model has a known price.
func (t *PriceTable) Cost(model string, tokensIn, tokensOut int) (float64, bool) {
	price, ok := t.Lookup(model)
	if !ok {
		return 0, false
	}
	return price.Cost(tokensIn, tokensOut), true
}

func normalizeModel(model string) string {
	normalized := strings.ToLower(strings.TrimSpace(model))
	if slash := strings.Index(normalized, "/"); slash >= 0 {
		normalized = normalized[slash+1:]
	}
	return normalized
}
