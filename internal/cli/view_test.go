package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RohanM-12/AgentCheck/internal/score"
	"github.com/RohanM-12/AgentCheck/internal/server"
	"github.com/RohanM-12/AgentCheck/internal/store"
)

type captureWriter struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	wrote chan struct{}
	once  sync.Once
}

func newCaptureWriter() *captureWriter {
	return &captureWriter{wrote: make(chan struct{})}
}

func (w *captureWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	written, err := w.buf.Write(data)
	w.once.Do(func() { close(w.wrote) })
	return written, err
}

func (w *captureWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func TestViewerURLNormalizesWildcardHosts(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"127.0.0.1:4321", "http://127.0.0.1:4321"},
		{"0.0.0.0:80", "http://127.0.0.1:80"},
		{"[::]:9000", "http://127.0.0.1:9000"},
		{"[::1]:9000", "http://[::1]:9000"},
	}
	for _, tc := range cases {
		addr, err := net.ResolveTCPAddr("tcp", tc.raw)
		if err != nil {
			t.Fatalf("parse %s: %v", tc.raw, err)
		}
		if got := viewerURL(addr); got != tc.want {
			t.Fatalf("viewerURL(%s) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestRunViewServesViewerAndShutsDown(t *testing.T) {
	database := testDatabase(t)
	app := &application{databasePath: database}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	output := newCaptureWriter()
	done := make(chan error, 1)
	go func() {
		done <- runView(ctx, output, app, &viewOptions{addr: "127.0.0.1:0", noOpen: true})
	}()

	select {
	case <-output.wrote:
	case <-time.After(5 * time.Second):
		t.Fatal("viewer did not print its URL")
	}
	match := regexp.MustCompile(`viewer listening at (http://\S+)`).FindStringSubmatch(output.String())
	if len(match) != 2 {
		t.Fatalf("unexpected view output %q", output.String())
	}
	baseURL := match[1]
	response, err := http.Get(baseURL + "/api/facets")
	if err != nil {
		t.Fatalf("get facets from viewer: %v", err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.Contains(string(body), `"suites"`) {
		t.Fatalf("unexpected facets response %d %s", response.StatusCode, body)
	}
	indexResponse, err := http.Get(baseURL + "/")
	if err != nil {
		t.Fatalf("get viewer index: %v", err)
	}
	indexBody, _ := io.ReadAll(indexResponse.Body)
	indexResponse.Body.Close()
	if indexResponse.StatusCode != http.StatusOK || !strings.Contains(string(indexBody), `<div id="root"></div>`) {
		t.Fatalf("unexpected viewer index %d %s", indexResponse.StatusCode, indexBody)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("view shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("viewer did not shut down after context cancellation")
	}
	if _, err := http.Get(baseURL + "/api/facets"); err == nil {
		t.Fatal("expected viewer to stop listening after shutdown")
	}
}

func TestEvalShortSuiteFlagStoresReplayTrace(t *testing.T) {
	serverState := &evalServer{reply: "A refund is on its way."}
	stub := httptest.NewServer(http.HandlerFunc(serverState.handler))
	defer stub.Close()

	database := testDatabase(t)
	ingestFixture(t, database, replayableTraceLine(t, "tr_local", "support triage local"))
	suitePath := writeSuiteFile(t, evalSuite(stub.URL, ""))

	output, err := runCommand(t, "--db", database, "eval", "-c", suitePath, "--no-cache", "--concurrency", "1", "--json")
	if err != nil {
		t.Fatalf("eval -c: %v\n%s", err, output)
	}
	var run score.Run
	if err := json.Unmarshal([]byte(output), &run); err != nil {
		t.Fatalf("decode eval run: %v\n%s", err, output)
	}
	replayedID := run.Cases[0].ReplayedID
	if replayedID == "" {
		t.Fatalf("expected replayed trace id: %+v", run.Cases[0])
	}
	repository, err := store.Open(database)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer repository.Close()
	replayed, err := repository.GetTrace(context.Background(), replayedID)
	if err != nil {
		t.Fatalf("replayed trace %s was not stored: %v", replayedID, err)
	}
	if replayed.SourceTraceID != "tr_local" || replayed.Model != "local-model" || len(replayed.Spans) == 0 {
		t.Fatalf("unexpected replay trace: %+v", replayed)
	}
	summaries, err := repository.ListTraces(context.Background(), 10)
	if err != nil {
		t.Fatalf("list traces: %v", err)
	}
	if len(summaries) != 2 {
		t.Fatalf("expected recorded and replayed trace, got %+v", summaries)
	}
}

func TestFullEvalFlowIntoReportsAndViewer(t *testing.T) {
	serverState := &evalServer{reply: "A refund is on its way."}
	stub := httptest.NewServer(http.HandlerFunc(serverState.handler))
	defer stub.Close()

	database := testDatabase(t)
	ingestFixture(t, database, replayableTraceLine(t, "tr_local", "support triage local"))
	suitePath := writeSuiteFile(t, evalSuite(stub.URL, ""))

	baselineOutput, err := runCommand(t, "--db", database, "eval", "-c", suitePath,
		"--tag", "baseline", "--no-cache", "--concurrency", "1", "--json")
	if err != nil {
		t.Fatalf("baseline eval: %v\n%s", err, baselineOutput)
	}
	var baselineRun score.Run
	if err := json.Unmarshal([]byte(baselineOutput), &baselineRun); err != nil {
		t.Fatalf("decode baseline run: %v", err)
	}

	serverState.setReply("I cannot help with that.")
	currentOutput, err := runCommand(t, "--db", database, "eval", "--suite", suitePath,
		"--tag", "pr-9", "--no-cache", "--concurrency", "1", "--allow-failures", "--json")
	if err != nil {
		t.Fatalf("current eval: %v\n%s", err, currentOutput)
	}
	var currentRun score.Run
	if err := json.Unmarshal([]byte(currentOutput), &currentRun); err != nil {
		t.Fatalf("decode current run: %v", err)
	}

	reportsDir := t.TempDir()
	junitPath := filepath.Join(reportsDir, "junit.xml")
	markdownPath := filepath.Join(reportsDir, "summary.md")
	compareOutput, err := runCommand(t, "--db", database, "compare",
		"--suite", "support triage", "--baseline-tag", "baseline", "--current-tag", "pr-9",
		"--junit", junitPath, "--markdown", markdownPath)
	if err == nil || !strings.Contains(err.Error(), "regressions exceed") {
		t.Fatalf("expected compare threshold failure, got %v\n%s", err, compareOutput)
	}
	if !strings.Contains(compareOutput, "refund reply") || !strings.Contains(compareOutput, "regressed") {
		t.Fatalf("unexpected compare output:\n%s", compareOutput)
	}
	junitData, err := os.ReadFile(junitPath)
	if err != nil {
		t.Fatalf("read junit: %v", err)
	}
	if !strings.Contains(string(junitData), `<failure`) || !strings.Contains(string(junitData), "refund reply") {
		t.Fatalf("unexpected junit report:\n%s", junitData)
	}
	markdownData, err := os.ReadFile(markdownPath)
	if err != nil {
		t.Fatalf("read markdown: %v", err)
	}
	if !strings.Contains(string(markdownData), "regressed") || !strings.Contains(string(markdownData), "refund reply") {
		t.Fatalf("unexpected markdown report:\n%s", markdownData)
	}

	repository, err := store.Open(database)
	if err != nil {
		t.Fatalf("open store for viewer: %v", err)
	}
	defer repository.Close()
	viewer := httptest.NewServer(server.New(repository))
	defer viewer.Close()

	status, body := httpGet(t, viewer.URL+"/api/runs?tag=baseline")
	if status != http.StatusOK || !strings.Contains(body, baselineRun.ID) {
		t.Fatalf("runs API missing baseline: %d %s", status, body)
	}
	compareURL := viewer.URL + "/api/compare?baseline=" + url.QueryEscape(baselineRun.ID) +
		"&current=" + url.QueryEscape(currentRun.ID)
	status, body = httpGet(t, compareURL)
	if status != http.StatusOK || !strings.Contains(body, `"status":"regressed"`) {
		t.Fatalf("compare API missing regression: %d %s", status, body)
	}
	caseURL := viewer.URL + "/api/runs/" + url.PathEscape(currentRun.ID) +
		"/cases/" + url.PathEscape("refund reply") + "?baseline=" + url.QueryEscape(baselineRun.ID)
	status, body = httpGet(t, caseURL)
	if status != http.StatusOK {
		t.Fatalf("case API failed: %d %s", status, body)
	}
	var caseResponse struct {
		Data struct {
			BaselineRunID string `json:"baseline_run_id"`
			BaselineCase  *struct {
				PassRate float64 `json:"pass_rate"`
			} `json:"baseline_case"`
			Repeats []struct {
				Result struct {
					Passed bool `json:"passed"`
				} `json:"result"`
				Trace struct {
					ID string `json:"id"`
				} `json:"trace"`
				BaselineTrace struct {
					ID string `json:"id"`
				} `json:"baseline_trace"`
				TraceDiff *struct {
					Diverged        bool   `json:"diverged"`
					Summary         string `json:"summary"`
					FirstDivergence *struct {
						ID     string `json:"id"`
						Name   string `json:"name"`
						Status string `json:"status"`
					} `json:"first_divergence"`
				} `json:"trace_diff"`
			} `json:"repeats"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &caseResponse); err != nil {
		t.Fatalf("decode case response: %v\n%s", err, body)
	}
	data := caseResponse.Data
	if data.BaselineRunID != baselineRun.ID || data.BaselineCase == nil || data.BaselineCase.PassRate != 1 {
		t.Fatalf("unexpected baseline case info: %+v", data)
	}
	if len(data.Repeats) != 1 || data.Repeats[0].Result.Passed {
		t.Fatalf("expected one failing repeat: %+v", data.Repeats)
	}
	repeat := data.Repeats[0]
	if repeat.Trace.ID != currentRun.Cases[0].ReplayedID || repeat.BaselineTrace.ID != baselineRun.Cases[0].ReplayedID {
		t.Fatalf("viewer did not load replay traces: current %q baseline %q", repeat.Trace.ID, repeat.BaselineTrace.ID)
	}
	if repeat.TraceDiff == nil || !repeat.TraceDiff.Diverged || repeat.TraceDiff.FirstDivergence == nil {
		t.Fatalf("expected a span-level divergence: %+v", repeat.TraceDiff)
	}
	if repeat.TraceDiff.FirstDivergence.Name != "classify ticket" || repeat.TraceDiff.FirstDivergence.Status != "changed" {
		t.Fatalf("unexpected divergence: %+v summary %q", repeat.TraceDiff.FirstDivergence, repeat.TraceDiff.Summary)
	}
}

func httpGet(t *testing.T, target string) (int, string) {
	t.Helper()
	response, err := http.Get(target)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read %s: %v", target, err)
	}
	return response.StatusCode, string(body)
}
