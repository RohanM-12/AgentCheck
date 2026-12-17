package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RohanM-12/AgentCheck/internal/provider"
	"github.com/RohanM-12/AgentCheck/internal/store"
	"github.com/RohanM-12/AgentCheck/internal/trace"
)

func replayableTraceLine(t *testing.T, id, name string) string {
	t.Helper()
	request, err := json.Marshal(provider.Request{
		System:    "You are a support triage assistant.",
		Messages:  []provider.Message{{Role: "user", Content: "Ticket: charged twice"}},
		MaxTokens: 256,
	})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	recorded := trace.Trace{
		ID:        id,
		Name:      name,
		StartedAt: time.Date(2026, 2, 11, 9, 0, 0, 0, time.UTC),
		Metadata:  map[string]string{"tag": "baseline"},
		Spans: []trace.Span{
			{ID: "step-1", Kind: trace.KindStep, Name: "handle ticket"},
			{ID: "llm-1", ParentID: "step-1", Kind: trace.KindLLM, Name: "classify ticket", Input: request, Output: json.RawMessage(`{"text":"recorded classification"}`), TokensIn: 5, TokensOut: 2},
			{ID: "tool-1", ParentID: "step-1", Kind: trace.KindTool, Name: "crm.lookup", Input: json.RawMessage(`{"email":"ada@example.com"}`), Output: json.RawMessage(`{"plan":"pro","open_invoices":2}`), LatencyMS: 120},
			{ID: "llm-2", ParentID: "step-1", Kind: trace.KindLLM, Name: "draft reply", Input: request, Output: json.RawMessage(`{"text":"recorded draft"}`), TokensIn: 6, TokensOut: 3},
			{ID: "tool-2", ParentID: "step-1", Kind: trace.KindTool, Name: "email.send", Input: json.RawMessage(`{"to":"ada@example.com"}`), Output: json.RawMessage(`{"message_id":"m_1"}`), LatencyMS: 30},
		},
	}
	data, err := json.Marshal(recorded)
	if err != nil {
		t.Fatalf("marshal trace: %v", err)
	}
	return string(data)
}

func writeTraceFile(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "traces.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write trace fixture: %v", err)
	}
	return path
}

func ingestFixture(t *testing.T, database string, lines ...string) {
	t.Helper()
	if output, err := runCommand(t, "--db", database, "ingest", writeTraceFile(t, lines...)); err != nil {
		t.Fatalf("ingest fixture: %v (%s)", err, output)
	}
}

func listSummaries(t *testing.T, database string) []store.Summary {
	t.Helper()
	output, err := runCommand(t, "--db", database, "list", "--json")
	if err != nil {
		t.Fatalf("list json: %v", err)
	}
	var summaries []store.Summary
	if err := json.Unmarshal([]byte(output), &summaries); err != nil {
		t.Fatalf("decode summaries: %v (%s)", err, output)
	}
	return summaries
}

func showTrace(t *testing.T, database, reference string) trace.Trace {
	t.Helper()
	output, err := runCommand(t, "--db", database, "show", reference, "--json")
	if err != nil {
		t.Fatalf("show json: %v", err)
	}
	var recorded trace.Trace
	if err := json.Unmarshal([]byte(output), &recorded); err != nil {
		t.Fatalf("decode trace: %v (%s)", err, output)
	}
	return recorded
}

type chatCompletionRequest struct {
	Model     string `json:"model"`
	MaxTokens int    `json:"max_tokens"`
	Messages  []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
}

func TestReplayOpenAICompatibleLocal(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []chatCompletionRequest
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		var decoded chatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&decoded); err != nil {
			t.Errorf("decode request: %v", err)
		}
		mu.Lock()
		requests = append(requests, decoded)
		call := len(requests)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if call == 1 {
			io.WriteString(w, `{"model":"qwen2.5-coder-7b-instruct","choices":[{"message":{"content":"billing/high"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":4}}`)
			return
		}
		io.WriteString(w, `{"model":"qwen2.5-coder-7b-instruct","choices":[{"message":{"content":"draft reply v2"},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":6}}`)
	}))
	t.Cleanup(server.Close)

	database := testDatabase(t)
	ingestFixture(t, database, replayableTraceLine(t, "tr_local", "support triage local"))

	output, err := runCommand(t, "--db", database, "replay",
		"--trace", "tr_local",
		"--model", "qwen2.5-coder-7b-instruct",
		"--provider", "openai-compatible",
		"--base-url", server.URL,
		"--no-cache")
	if err != nil {
		t.Fatalf("replay: %v\n%s", err, output)
	}
	for _, expected := range []string{
		"replayed tr_local -> rp_",
		"model qwen2.5-coder-7b-instruct",
		"calls 2",
		"cached 0",
		"tools 2",
		"cost $0.0000",
		"replayed 1 trace · 2 calls · 0 cached · 2 tools substituted · cost $0.0000",
	} {
		if !strings.Contains(output, expected) {
			t.Errorf("replay output missing %q:\n%s", expected, output)
		}
	}

	mu.Lock()
	captured := append([]chatCompletionRequest(nil), requests...)
	mu.Unlock()
	if len(captured) != 2 {
		t.Fatalf("expected 2 provider requests, got %d", len(captured))
	}
	if captured[0].Model != "qwen2.5-coder-7b-instruct" || captured[0].MaxTokens != 256 {
		t.Fatalf("unexpected first request %+v", captured[0])
	}
	if captured[0].Messages[0].Role != "system" || captured[0].Messages[0].Content != "You are a support triage assistant." {
		t.Fatalf("unexpected system message %+v", captured[0].Messages)
	}
	secondMessages := captured[1].Messages
	if len(secondMessages) != 4 {
		t.Fatalf("expected 4 messages in second call, got %+v", secondMessages)
	}
	if secondMessages[2].Role != "assistant" || secondMessages[2].Content != "billing/high" {
		t.Fatalf("expected replayed assistant turn, got %+v", secondMessages[2])
	}
	if secondMessages[3].Role != "user" || !strings.Contains(secondMessages[3].Content, `{"plan":"pro","open_invoices":2}`) {
		t.Fatalf("expected substituted recorded tool output, got %+v", secondMessages[3])
	}

	summaries := listSummaries(t, database)
	if len(summaries) != 2 {
		t.Fatalf("expected original and replay, got %d", len(summaries))
	}
	replayedSummary := summaries[0]
	if replayedSummary.SourceTraceID != "tr_local" || replayedSummary.Model != "qwen2.5-coder-7b-instruct" {
		t.Fatalf("unexpected replay summary %+v", replayedSummary)
	}
	if replayedSummary.CostUSD != 0 || replayedSummary.Metadata["priced"] != "true" {
		t.Fatalf("expected free local replay, got %+v", replayedSummary)
	}
	if replayedSummary.Spans != 5 {
		t.Fatalf("expected 5 spans in replay, got %d", replayedSummary.Spans)
	}

	listOutput, err := runCommand(t, "--db", database, "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(listOutput, "qwen2.5-coder-7b-instruct") || !strings.Contains(listOutput, "$0.0000") {
		t.Fatalf("list output missing replay columns:\n%s", listOutput)
	}

	showOutput, err := runCommand(t, "--db", database, "show", replayedSummary.ID)
	if err != nil {
		t.Fatalf("show replay: %v", err)
	}
	for _, expected := range []string{
		"replay of tr_local · model qwen2.5-coder-7b-instruct · cost $0.0000",
		"step handle ticket",
		"llm classify ticket",
		"tool crm.lookup",
		"tool email.send",
	} {
		if !strings.Contains(showOutput, expected) {
			t.Errorf("show output missing %q:\n%s", expected, showOutput)
		}
	}

	replayedTrace := showTrace(t, database, replayedSummary.ID)
	var firstResponse provider.Response
	if err := json.Unmarshal(replayedTrace.Spans[1].Output, &firstResponse); err != nil {
		t.Fatalf("decode replayed response: %v", err)
	}
	if firstResponse.Text != "billing/high" || firstResponse.TokensIn != 12 || firstResponse.TokensOut != 4 {
		t.Fatalf("unexpected replayed response %+v", firstResponse)
	}
	var toolOutput map[string]any
	if err := json.Unmarshal(replayedTrace.Spans[2].Output, &toolOutput); err != nil {
		t.Fatalf("decode tool output: %v", err)
	}
	if toolOutput["plan"] != "pro" || toolOutput["open_invoices"] != float64(2) {
		t.Fatalf("recorded tool output not preserved: %v", toolOutput)
	}
}

func newAnthropicTestServer(t *testing.T, responses func(call int, w http.ResponseWriter)) *httptest.Server {
	t.Helper()
	var (
		mu    sync.Mutex
		calls int
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("x-api-key") != "test-key" {
			t.Errorf("unexpected api key %q", r.Header.Get("x-api-key"))
		}
		mu.Lock()
		calls++
		call := calls
		mu.Unlock()
		responses(call, w)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestReplayAnthropicReportsCostAndCaches(t *testing.T) {
	server := newAnthropicTestServer(t, func(call int, w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"model":"claude-sonnet-4-5","stop_reason":"end_turn","content":[{"type":"text","text":"reply-%d"}],"usage":{"input_tokens":1000,"output_tokens":500}}`, call)
	})

	database := testDatabase(t)
	cacheDir := filepath.Join(t.TempDir(), "cache")
	ingestFixture(t, database, replayableTraceLine(t, "tr_anthropic", "support triage anthropic"))

	baseArgs := []string{
		"--db", database, "replay",
		"--trace", "tr_anthropic",
		"--model", "claude-sonnet-4-5",
		"--provider", "anthropic",
		"--base-url", server.URL,
		"--api-key", "test-key",
		"--cache-dir", cacheDir,
	}

	firstOutput, err := runCommand(t, baseArgs...)
	if err != nil {
		t.Fatalf("first replay: %v\n%s", err, firstOutput)
	}
	for _, expected := range []string{"calls 2", "cached 0", "cost $0.0210", "cost $0.0210\n"} {
		if !strings.Contains(firstOutput, expected) {
			t.Errorf("first replay output missing %q:\n%s", expected, firstOutput)
		}
	}

	secondOutput, err := runCommand(t, baseArgs...)
	if err != nil {
		t.Fatalf("second replay: %v\n%s", err, secondOutput)
	}
	for _, expected := range []string{"calls 2", "cached 2", "cost $0.0210"} {
		if !strings.Contains(secondOutput, expected) {
			t.Errorf("second replay output missing %q:\n%s", expected, secondOutput)
		}
	}

	summaries := listSummaries(t, database)
	if len(summaries) != 3 {
		t.Fatalf("expected 1 original and 2 replays, got %d", len(summaries))
	}
	seenIDs := map[string]bool{}
	for _, summary := range summaries[:2] {
		if summary.SourceTraceID != "tr_anthropic" || summary.Model != "claude-sonnet-4-5" {
			t.Fatalf("unexpected replay summary %+v", summary)
		}
		if math.Abs(summary.CostUSD-0.021) > 1e-12 {
			t.Fatalf("expected cost 0.021, got %v", summary.CostUSD)
		}
		if summary.Metadata["priced"] != "true" || summary.Failures != 0 {
			t.Fatalf("unexpected replay metadata %+v", summary)
		}
		if seenIDs[summary.ID] {
			t.Fatalf("replays reused trace id %s", summary.ID)
		}
		seenIDs[summary.ID] = true
	}

	showOutput, err := runCommand(t, "--db", database, "show", summaries[0].ID)
	if err != nil {
		t.Fatalf("show replay: %v", err)
	}
	if !strings.Contains(showOutput, "replay of tr_anthropic · model claude-sonnet-4-5 · cost $0.0210") {
		t.Fatalf("show output missing replay header:\n%s", showOutput)
	}

	listOutput, err := runCommand(t, "--db", database, "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(listOutput, "claude-sonnet-4-5") || !strings.Contains(listOutput, "$0.0210") {
		t.Fatalf("list output missing cost columns:\n%s", listOutput)
	}

	noCacheArgs := append(append([]string(nil), baseArgs...), "--no-cache")
	thirdOutput, err := runCommand(t, noCacheArgs...)
	if err != nil {
		t.Fatalf("third replay: %v\n%s", err, thirdOutput)
	}
	if !strings.Contains(thirdOutput, "cached 0") {
		t.Fatalf("expected --no-cache to bypass cache:\n%s", thirdOutput)
	}
	if summariesAfter := listSummaries(t, database); len(summariesAfter) != 4 {
		t.Fatalf("expected 4 stored traces, got %d", len(summariesAfter))
	}
}

func TestReplayMatchesRecordedCachedOutputText(t *testing.T) {
	server := newAnthropicTestServer(t, func(call int, w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"reply-%d"}],"usage":{"input_tokens":10,"output_tokens":5}}`, call)
	})

	database := testDatabase(t)
	cacheDir := filepath.Join(t.TempDir(), "cache")
	ingestFixture(t, database, replayableTraceLine(t, "tr_cache", "cache test"))

	args := []string{
		"--db", database, "replay",
		"--trace", "tr_cache",
		"--model", "claude-sonnet-4-5",
		"--provider", "anthropic",
		"--base-url", server.URL,
		"--api-key", "test-key",
		"--cache-dir", cacheDir,
	}
	if output, err := runCommand(t, args...); err != nil {
		t.Fatalf("first replay: %v\n%s", err, output)
	}
	if output, err := runCommand(t, args...); err != nil {
		t.Fatalf("second replay: %v\n%s", err, output)
	}

	summaries := listSummaries(t, database)
	if len(summaries) != 3 {
		t.Fatalf("expected 3 stored traces, got %d", len(summaries))
	}
	newest := showTrace(t, database, summaries[0].ID)
	cachedRun := showTrace(t, database, summaries[1].ID)
	var newestResponse, cachedResponse provider.Response
	json.Unmarshal(newest.Spans[1].Output, &newestResponse)
	json.Unmarshal(cachedRun.Spans[1].Output, &cachedResponse)
	if newestResponse.Text != cachedResponse.Text {
		t.Fatalf("cached replay returned different text: %q vs %q", newestResponse.Text, cachedResponse.Text)
	}
}

func TestReplayUnpricedModelIsReported(t *testing.T) {
	server := newAnthropicTestServer(t, func(call int, w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"model":"mystery-model","content":[{"type":"text","text":"hi"}],"usage":{"input_tokens":10,"output_tokens":5}}`)
	})

	database := testDatabase(t)
	ingestFixture(t, database, replayableTraceLine(t, "tr_unpriced", "unpriced test"))

	output, err := runCommand(t, "--db", database, "replay",
		"--trace", "tr_unpriced",
		"--model", "mystery-model",
		"--provider", "anthropic",
		"--base-url", server.URL,
		"--api-key", "test-key",
		"--no-cache")
	if err != nil {
		t.Fatalf("replay: %v\n%s", err, output)
	}
	if !strings.Contains(output, "cost unpriced") || !strings.Contains(output, "(1 unpriced)") {
		t.Fatalf("expected unpriced reporting:\n%s", output)
	}

	summaries := listSummaries(t, database)
	if summaries[0].Metadata["priced"] != "false" || summaries[0].CostUSD != 0 {
		t.Fatalf("expected stored unpriced replay, got %+v", summaries[0])
	}
	listOutput, err := runCommand(t, "--db", database, "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(listOutput, "unpriced") {
		t.Fatalf("list output expected unpriced label:\n%s", listOutput)
	}
	showOutput, err := runCommand(t, "--db", database, "show", summaries[0].ID)
	if err != nil {
		t.Fatalf("show: %v", err)
	}
	if !strings.Contains(showOutput, "cost unpriced") {
		t.Fatalf("show output expected unpriced cost:\n%s", showOutput)
	}
}

func TestReplayRetriesRateLimit(t *testing.T) {
	var (
		mu    sync.Mutex
		calls int
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		call := calls
		mu.Unlock()
		if call == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"error":"slow down"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1000,"output_tokens":500}}`)
	}))
	t.Cleanup(server.Close)

	database := testDatabase(t)
	ingestFixture(t, database, replayableTraceLine(t, "tr_retry", "retry test"))

	output, err := runCommand(t, "--db", database, "replay",
		"--trace", "tr_retry",
		"--model", "claude-sonnet-4-5",
		"--provider", "anthropic",
		"--base-url", server.URL,
		"--api-key", "test-key",
		"--max-attempts", "3",
		"--retry-base", "1ms",
		"--retry-max", "2ms",
		"--no-cache")
	if err != nil {
		t.Fatalf("replay: %v\n%s", err, output)
	}
	if !strings.Contains(output, "calls 2") || !strings.Contains(output, "cost $0.0210") {
		t.Fatalf("unexpected replay output:\n%s", output)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 3 {
		t.Fatalf("expected 2 calls plus 1 retry, got %d provider hits", calls)
	}
}

func TestReplayMultipleTracesInOneCommand(t *testing.T) {
	var (
		mu    sync.Mutex
		calls int
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"model":"local-model","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
	}))
	t.Cleanup(server.Close)

	database := testDatabase(t)
	ingestFixture(t, database,
		replayableTraceLine(t, "tr_one", "first trace"),
		replayableTraceLine(t, "tr_two", "second trace"),
	)

	output, err := runCommand(t, "--db", database, "replay",
		"--trace", "tr_one",
		"--trace", "tr_two",
		"--model", "local-model",
		"--provider", "openai-compatible",
		"--base-url", server.URL,
		"--concurrency", "2",
		"--no-cache")
	if err != nil {
		t.Fatalf("replay: %v\n%s", err, output)
	}
	for _, expected := range []string{"replayed tr_one -> rp_", "replayed tr_two -> rp_", "replayed 2 traces · 4 calls"} {
		if !strings.Contains(output, expected) {
			t.Errorf("replay output missing %q:\n%s", expected, output)
		}
	}
	mu.Lock()
	observedCalls := calls
	mu.Unlock()
	if observedCalls != 4 {
		t.Fatalf("expected 4 provider calls, got %d", observedCalls)
	}

	sources := map[string]bool{}
	for _, summary := range listSummaries(t, database) {
		if summary.SourceTraceID != "" {
			sources[summary.SourceTraceID] = true
		}
	}
	if !sources["tr_one"] || !sources["tr_two"] || len(sources) != 2 {
		t.Fatalf("expected replays for both traces, got %v", sources)
	}
}

func TestReplayValidationErrors(t *testing.T) {
	database := testDatabase(t)
	t.Setenv(anthropicKeyEnv, "")

	cases := []struct {
		name     string
		args     []string
		expected string
	}{
		{
			name:     "missing trace",
			args:     []string{"--db", database, "replay", "--model", "claude-sonnet-4-5"},
			expected: "at least one --trace",
		},
		{
			name:     "missing model",
			args:     []string{"--db", database, "replay", "--trace", "tr_x"},
			expected: "replay needs --model",
		},
		{
			name:     "unknown provider",
			args:     []string{"--db", database, "replay", "--trace", "tr_x", "--model", "m", "--provider", "bogus"},
			expected: "unknown provider",
		},
		{
			name:     "invalid concurrency",
			args:     []string{"--db", database, "replay", "--trace", "tr_x", "--model", "m", "--concurrency", "0"},
			expected: "concurrency must be at least 1",
		},
		{
			name:     "invalid attempts",
			args:     []string{"--db", database, "replay", "--trace", "tr_x", "--model", "m", "--max-attempts", "0"},
			expected: "max-attempts must be at least 1",
		},
		{
			name:     "invalid retry delay",
			args:     []string{"--db", database, "replay", "--trace", "tr_x", "--model", "m", "--retry-base", "0s"},
			expected: "retry delays must be positive",
		},
		{
			name:     "missing anthropic key",
			args:     []string{"--db", database, "replay", "--trace", "tr_x", "--model", "claude-sonnet-4-5"},
			expected: "api key is required",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := runCommand(t, testCase.args...)
			if err == nil || !strings.Contains(err.Error(), testCase.expected) {
				t.Fatalf("expected error containing %q, got %v", testCase.expected, err)
			}
		})
	}
}

func TestReplayMissingTraceReference(t *testing.T) {
	database := testDatabase(t)
	_, err := runCommand(t, "--db", database, "replay",
		"--trace", "tr_missing",
		"--model", "local-model",
		"--provider", "openai-compatible",
		"--base-url", "http://127.0.0.1:1",
		"--no-cache")
	if err == nil || !strings.Contains(err.Error(), "trace not found") {
		t.Fatalf("expected trace not found, got %v", err)
	}
}

func TestReplayFailedTraceReportsAndExitsNonZero(t *testing.T) {
	database := testDatabase(t)
	if output, err := runCommand(t, "--db", database, "ingest", sampleTraces); err != nil {
		t.Fatalf("ingest sample: %v (%s)", err, output)
	}

	output, err := runCommand(t, "--db", database, "replay",
		"--trace", "tr_demo_support_v1",
		"--model", "claude-sonnet-4-5",
		"--provider", "anthropic",
		"--api-key", "test-key",
		"--no-cache")
	if err == nil {
		t.Fatalf("expected replay failure, got output:\n%s", output)
	}
	if !strings.Contains(output, "failed tr_demo_support_v1") || !strings.Contains(err.Error(), "replayable request") {
		t.Fatalf("expected replayable request failure, got error %v and output:\n%s", err, output)
	}
	if summaries := listSummaries(t, database); len(summaries) != 2 {
		t.Fatalf("failed replay must not be stored, got %d traces", len(summaries))
	}
}
