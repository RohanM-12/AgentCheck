package provider

import (
	"math"
	"testing"
)

func TestPriceCost(t *testing.T) {
	price := Price{InputPerMillion: 3, OutputPerMillion: 15}
	if cost := price.Cost(1_000_000, 0); cost != 3 {
		t.Fatalf("expected $3 for 1M input tokens, got %v", cost)
	}
	if cost := price.Cost(0, 1_000_000); cost != 15 {
		t.Fatalf("expected $15 for 1M output tokens, got %v", cost)
	}
	if cost := price.Cost(0, 0); cost != 0 {
		t.Fatalf("expected $0 for no tokens, got %v", cost)
	}
	if cost := price.Cost(1000, 500); math.Abs(cost-0.0105) > 1e-12 {
		t.Fatalf("expected $0.0105, got %v", cost)
	}
}

func TestPriceTableLookup(t *testing.T) {
	table := DefaultPriceTable()

	found := []struct {
		model string
		in    float64
		out   float64
	}{
		{"claude-sonnet-4-5", 3, 15},
		{"anthropic/claude-sonnet-4-5", 3, 15},
		{"CLAUDE-SONNET-4-5", 3, 15},
		{"claude-sonnet-4-5-20250929", 3, 15},
		{"claude-haiku-4-5-20251001", 1, 5},
		{"gpt-4o-mini", 0.15, 0.60},
		{"gpt-4o-mini-2024-07-18", 0.15, 0.60},
		{"openai/gpt-4o-2024-08-06", 2.50, 10},
	}
	for _, testCase := range found {
		price, ok := table.Lookup(testCase.model)
		if !ok {
			t.Fatalf("expected %q to be priced", testCase.model)
		}
		if price.InputPerMillion != testCase.in || price.OutputPerMillion != testCase.out {
			t.Errorf("price for %q = %+v, want %v/%v", testCase.model, price, testCase.in, testCase.out)
		}
	}

	missing := []string{"", "unknown-model", "gpt-4obviously", "qwen2.5-coder-7b-instruct", "local/llama-3"}
	for _, model := range missing {
		if price, ok := table.Lookup(model); ok {
			t.Errorf("expected %q to be unpriced, got %+v", model, price)
		}
	}
}

func TestPriceTableCostAndCustomEntries(t *testing.T) {
	table := NewPriceTable(map[string]Price{
		"Model-A": {InputPerMillion: 1, OutputPerMillion: 2},
	})
	cost, ok := table.Cost("model-a", 2_000_000, 500_000)
	if !ok || cost != 3 {
		t.Fatalf("expected $3, got %v (ok=%v)", cost, ok)
	}
	if cost, ok := table.Cost("model-b", 100, 100); ok || cost != 0 {
		t.Fatalf("expected unpriced result, got %v (ok=%v)", cost, ok)
	}
}

func TestDefaultPriceTableAllPositive(t *testing.T) {
	table := DefaultPriceTable()
	if len(table.prices) == 0 {
		t.Fatal("expected default prices")
	}
	for model, price := range table.prices {
		if price.InputPerMillion <= 0 || price.OutputPerMillion <= 0 {
			t.Errorf("model %q must have positive prices, got %+v", model, price)
		}
	}
}
