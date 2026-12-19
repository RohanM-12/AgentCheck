package server_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RohanM-12/AgentCheck/internal/compare"
	"github.com/RohanM-12/AgentCheck/internal/score"
	"github.com/RohanM-12/AgentCheck/internal/server"
	"github.com/RohanM-12/AgentCheck/internal/store"
	"github.com/RohanM-12/AgentCheck/internal/trace"
)

type viewerFixture struct {
	server *httptest.Server
	base   time.Time
}

func newViewerFixture(t *testing.T) *viewerFixture {
	t.Helper()
	repository, err := store.Open(filepath.Join(t.TempDir(), "viewer.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		repository.Close()
	})
	ctx := context.Background()
	base := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

	recorded := &trace.Trace{
		ID:        "tr_recorded",
		Name:      "support triage",
		StartedAt: base,
		Metadata:  map[string]string{"tag": "fixture"},
		Model:     "claude-sonnet-4-5",
		Spans: []trace.Span{
			{ID: "s1", Kind: trace.KindLLM, Name: "classify ticket", Input: json.RawMessage(`{"ticket":"refund"}`), Output: json.RawMessage(`{"text":"billing"}`), TokensIn: 20, TokensOut: 3, LatencyMS: 100},
			{ID: "s2", ParentID: "s1", Kind: trace.KindTool, Name: "crm.lookup", Output: json.RawMessage(`{"plan":"pro"}`), LatencyMS: 20},
			{ID: "s3", ParentID: "s1", Kind: trace.KindLLM, Name: "draft reply", Output: json.RawMessage(`{"text":"refund approved"}`), TokensIn: 30, TokensOut: 5, LatencyMS: 180},
		},
	}
	baseReplay := replayTrace("rp_base", "tr_recorded", base.Add(time.Minute), `{"text":"refund approved"}`)
	currentReplay := replayTrace("rp_cur", "tr_recorded", base.Add(2*time.Minute), `{"text":"I cannot help with that."}`)
	apologyBaseReplay := replayTrace("rp_apology_base", "tr_recorded", base.Add(time.Minute), `{"text":"sorry"}`)
	apologyCurrentReplay := replayTrace("rp_apology_current", "tr_recorded", base.Add(2*time.Minute), `{"text":"sorry"}`)
	for _, item := range []*trace.Trace{recorded, baseReplay, currentReplay, apologyBaseReplay, apologyCurrentReplay} {
		if err := repository.SaveTrace(ctx, item); err != nil {
			t.Fatalf("save trace %s: %v", item.ID, err)
		}
	}

	baseline := &score.Run{
		ID:        "ev_base",
		Suite:     "support triage",
		Model:     "local-model",
		Tag:       "main",
		StartedAt: base.Add(time.Minute),
		EndedAt:   base.Add(time.Minute + 3*time.Second),
		Cases: []score.CaseResult{
			{
				Name:       "refund reply",
				TraceID:    "tr_recorded",
				ReplayedID: "rp_base",
				Repeat:     1,
				Passed:     true,
				CostUSD:    0.01,
				DurationMS: 300,
				Assertions: []score.AssertionResult{
					{Type: "contains", Target: "output", Passed: true, Message: "output contains refund"},
					{Type: "llm_judge", Target: "output", Passed: true, Score: 0.9, Message: "helpful"},
				},
			},
			{
				Name:       "apology offered",
				TraceID:    "tr_recorded",
				ReplayedID: "rp_apology_base",
				Repeat:     1,
				Passed:     true,
				CostUSD:    0.02,
				DurationMS: 210,
				Assertions: []score.AssertionResult{{Type: "contains", Target: "output", Passed: true, Message: "output contains sorry"}},
			},
		},
	}
	current := &score.Run{
		ID:        "ev_cur",
		Suite:     "support triage",
		Model:     "local-model",
		Tag:       "pr-12",
		StartedAt: base.Add(2 * time.Minute),
		EndedAt:   base.Add(2*time.Minute + 4*time.Second),
		Cases: []score.CaseResult{
			{
				Name:       "refund reply",
				TraceID:    "tr_recorded",
				ReplayedID: "rp_cur",
				Repeat:     1,
				Passed:     false,
				CostUSD:    0.015,
				DurationMS: 320,
				Assertions: []score.AssertionResult{
					{Type: "contains", Target: "output", Passed: false, Message: "output does not contain refund"},
					{Type: "llm_judge", Target: "output", Passed: false, Score: 0.1, Message: "does not help", Unpriced: true},
				},
			},
			{
				Name:       "apology offered",
				TraceID:    "tr_recorded",
				ReplayedID: "rp_apology_current",
				Repeat:     1,
				Passed:     true,
				CostUSD:    0.02,
				DurationMS: 200,
				Assertions: []score.AssertionResult{{Type: "contains", Target: "output", Passed: true, Message: "output contains sorry"}},
			},
			{
				Name:       "legacy case",
				TraceID:    "tr_recorded",
				ReplayedID: "rp_unstored",
				Repeat:     1,
				Passed:     false,
				Unpriced:   true,
				Error:      "provider timeout",
				Assertions: []score.AssertionResult{},
				DurationMS: 0,
			},
		},
	}
	for _, run := range []*score.Run{baseline, current} {
		if err := repository.SaveEvalRun(ctx, run); err != nil {
			t.Fatalf("save eval run %s: %v", run.ID, err)
		}
	}

	httpServer := httptest.NewServer(server.New(repository))
	t.Cleanup(httpServer.Close)
	return &viewerFixture{server: httpServer, base: base}
}

func replayTrace(id, sourceID string, started time.Time, reply string) *trace.Trace {
	return &trace.Trace{
		ID:            id,
		Name:          "support triage",
		StartedAt:     started,
		SourceTraceID: sourceID,
		Model:         "local-model",
		Spans: []trace.Span{
			{ID: "s1", Kind: trace.KindLLM, Name: "classify ticket", Input: json.RawMessage(`{"ticket":"refund"}`), Output: json.RawMessage(`{"text":"billing"}`), TokensIn: 20, TokensOut: 3, LatencyMS: 100},
			{ID: "s2", ParentID: "s1", Kind: trace.KindTool, Name: "crm.lookup", Output: json.RawMessage(`{"plan":"pro"}`), LatencyMS: 20},
			{ID: "s3", ParentID: "s1", Kind: trace.KindLLM, Name: "draft reply", Output: json.RawMessage(reply), TokensIn: 31, TokensOut: 6, LatencyMS: 190},
		},
	}
}

func (f *viewerFixture) get(t *testing.T, path string) (int, []byte, http.Header) {
	t.Helper()
	response, err := http.Get(f.server.URL + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read %s response: %v", path, err)
	}
	return response.StatusCode, body, response.Header
}

type responseMeta struct {
	Meta *struct {
		Count int `json:"count"`
		Limit int `json:"limit"`
	} `json:"meta"`
}

func (f *viewerFixture) getData(t *testing.T, path string, target any) *responseMeta {
	t.Helper()
	status, body, _ := f.get(t, path)
	if status != http.StatusOK {
		t.Fatalf("GET %s: status %d body %s", path, status, body)
	}
	var raw struct {
		Data json.RawMessage `json:"data"`
		Meta *struct {
			Count int `json:"count"`
			Limit int `json:"limit"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("decode %s envelope: %v\n%s", path, err, body)
	}
	if target != nil {
		if err := json.Unmarshal(raw.Data, target); err != nil {
			t.Fatalf("decode %s data: %v\n%s", path, err, raw.Data)
		}
	}
	return &responseMeta{Meta: raw.Meta}
}

func TestViewerFacetsAndRunsList(t *testing.T) {
	fixture := newViewerFixture(t)

	var facets store.EvalFacets
	fixture.getData(t, "/api/facets", &facets)
	if len(facets.Suites) != 1 || facets.Suites[0] != "support triage" {
		t.Fatalf("unexpected suites %v", facets.Suites)
	}
	if len(facets.Tags) != 2 || facets.Tags[0] != "main" || facets.Tags[1] != "pr-12" {
		t.Fatalf("unexpected tags %v", facets.Tags)
	}

	var runs []score.RunSummary
	envelope := fixture.getData(t, "/api/runs", &runs)
	if len(runs) != 2 || runs[0].ID != "ev_cur" || runs[1].ID != "ev_base" {
		t.Fatalf("unexpected runs %+v", runs)
	}
	if envelope.Meta == nil || envelope.Meta.Count != 2 {
		t.Fatalf("unexpected list meta %+v", envelope.Meta)
	}

	fixture.getData(t, "/api/runs?tag=main", &runs)
	if len(runs) != 1 || runs[0].ID != "ev_base" {
		t.Fatalf("tag filter failed: %+v", runs)
	}
	fixture.getData(t, "/api/runs?suite=support+triage&tag=pr-12", &runs)
	if len(runs) != 1 || runs[0].ID != "ev_cur" {
		t.Fatalf("suite and tag filter failed: %+v", runs)
	}
	envelope = fixture.getData(t, "/api/runs?limit=1", &runs)
	if len(runs) != 1 || envelope.Meta == nil || envelope.Meta.Limit != 1 {
		t.Fatalf("limit failed: %+v meta %+v", runs, envelope.Meta)
	}

	status, body, _ := fixture.get(t, "/api/runs?limit=nope")
	if status != http.StatusBadRequest || !strings.Contains(string(body), "BAD_REQUEST") {
		t.Fatalf("expected 400 for bad limit, got %d %s", status, body)
	}
}

type caseResponse struct {
	RunID         string             `json:"run_id"`
	BaselineRunID string             `json:"baseline_run_id"`
	Case          score.CaseSummary  `json:"case"`
	BaselineCase  *score.CaseSummary `json:"baseline_case"`
	SourceTrace   *trace.Trace       `json:"source_trace"`
	Repeats       []struct {
		Result        score.CaseResult   `json:"result"`
		Trace         *trace.Trace       `json:"trace"`
		TraceError    string             `json:"trace_error"`
		BaselineTrace *trace.Trace       `json:"baseline_trace"`
		TraceDiff     *compare.TraceDiff `json:"trace_diff"`
	} `json:"repeats"`
}

func TestViewerRunDetailAndCaseTraceDiff(t *testing.T) {
	fixture := newViewerFixture(t)

	var detail struct {
		Run     score.Run           `json:"run"`
		Summary score.RunSummary    `json:"summary"`
		Cases   []score.CaseSummary `json:"cases"`
	}
	fixture.getData(t, "/api/runs/ev_cur", &detail)
	if detail.Run.ID != "ev_cur" || detail.Summary.FailedCases != 2 || detail.Summary.Cases != 3 {
		t.Fatalf("unexpected run detail summary %+v", detail.Summary)
	}
	if len(detail.Cases) != 3 || detail.Cases[0].Name != "refund reply" || len(detail.Cases[0].Failures) != 2 {
		t.Fatalf("unexpected case summaries %+v", detail.Cases)
	}
	if detail.Cases[0].Assertions != 2 || detail.Cases[0].PassRate != 0 {
		t.Fatalf("unexpected case stats %+v", detail.Cases[0])
	}
	fixture.getData(t, "/api/runs/ev_base", &detail)
	if detail.Run.ID != "ev_base" || detail.Summary.PassedCases != 2 {
		t.Fatalf("prefix resolution failed %+v", detail.Summary)
	}

	var caseData caseResponse
	fixture.getData(t, "/api/runs/ev_cur/cases/refund%20reply?baseline=ev_base", &caseData)
	if caseData.RunID != "ev_cur" || caseData.BaselineRunID != "ev_base" {
		t.Fatalf("unexpected ids %+v", caseData)
	}
	if caseData.BaselineCase == nil || caseData.BaselineCase.PassRate != 1 {
		t.Fatalf("missing baseline case summary %+v", caseData.BaselineCase)
	}
	if caseData.SourceTrace == nil || caseData.SourceTrace.ID != "tr_recorded" || len(caseData.SourceTrace.Spans) != 3 {
		t.Fatalf("missing source trace %+v", caseData.SourceTrace)
	}
	if len(caseData.Repeats) != 1 {
		t.Fatalf("expected one repeat, got %d", len(caseData.Repeats))
	}
	repeat := caseData.Repeats[0]
	if repeat.Result.Passed || repeat.Trace == nil || repeat.Trace.ID != "rp_cur" {
		t.Fatalf("unexpected current repeat %+v", repeat)
	}
	if repeat.BaselineTrace == nil || repeat.BaselineTrace.ID != "rp_base" {
		t.Fatalf("missing baseline trace %+v", repeat.BaselineTrace)
	}
	if repeat.TraceDiff == nil || !repeat.TraceDiff.Diverged || repeat.TraceDiff.FirstDivergence == nil {
		t.Fatalf("expected trace divergence %+v", repeat.TraceDiff)
	}
	if repeat.TraceDiff.FirstDivergence.ID != "s3" || repeat.TraceDiff.Summary != "span draft reply changed: output" {
		t.Fatalf("unexpected first divergence %+v summary %q", repeat.TraceDiff.FirstDivergence, repeat.TraceDiff.Summary)
	}
	if repeat.TraceError != "" {
		t.Fatalf("unexpected trace error %q", repeat.TraceError)
	}

	var noBaseline caseResponse
	fixture.getData(t, "/api/runs/ev_cur/cases/refund%20reply", &noBaseline)
	if noBaseline.BaselineRunID != "" || noBaseline.BaselineCase != nil || noBaseline.Repeats[0].TraceDiff != nil || noBaseline.Repeats[0].BaselineTrace != nil {
		t.Fatalf("expected no baseline diff without baseline parameter: %+v", noBaseline)
	}

	var legacy caseResponse
	fixture.getData(t, "/api/runs/ev_cur/cases/legacy%20case?baseline=ev_base", &legacy)
	if legacy.BaselineCase != nil {
		t.Fatalf("legacy case should not exist in baseline: %+v", legacy.BaselineCase)
	}
	legacyRepeat := legacy.Repeats[0]
	if legacyRepeat.Trace == nil || legacyRepeat.Trace.ID != "tr_recorded" {
		t.Fatalf("expected recorded trace fallback, got %+v", legacyRepeat.Trace)
	}
	if !strings.Contains(legacyRepeat.TraceError, "rp_unstored") {
		t.Fatalf("expected note about missing replayed trace, got %q", legacyRepeat.TraceError)
	}
	if legacyRepeat.TraceDiff != nil {
		t.Fatalf("expected no baseline result to diff against, got %+v", legacyRepeat.TraceDiff)
	}

	status, body, _ := fixture.get(t, "/api/runs/ev_cur/cases/missing")
	if status != http.StatusNotFound || !strings.Contains(string(body), "NOT_FOUND") {
		t.Fatalf("expected 404 for missing case, got %d %s", status, body)
	}
	status, body, _ = fixture.get(t, "/api/runs/ev_missing")
	if status != http.StatusNotFound || !strings.Contains(string(body), "NOT_FOUND") {
		t.Fatalf("expected 404 for missing run, got %d %s", status, body)
	}
	status, body, _ = fixture.get(t, "/api/runs/ev_cur/cases/refund%20reply?baseline=ev_missing")
	if status != http.StatusNotFound {
		t.Fatalf("expected 404 for missing baseline, got %d %s", status, body)
	}
}

func TestViewerCompareEndpoint(t *testing.T) {
	fixture := newViewerFixture(t)

	var report compare.Report
	fixture.getData(t, "/api/compare?baseline=ev_base&current=ev_cur", &report)
	if report.Suite != "support triage" || report.Regressions != 1 || report.New != 1 || report.Unchanged != 1 {
		t.Fatalf("unexpected report counts: regressions %d improvements %d new %d removed %d unchanged %d flaky %d",
			report.Regressions, report.Improvements, report.New, report.Removed, report.Unchanged, report.Flaky)
	}
	if len(report.Cases) != 3 {
		t.Fatalf("expected 3 case deltas, got %d", len(report.Cases))
	}
	var refund *compare.CaseDelta
	for index := range report.Cases {
		if report.Cases[index].Name == "refund reply" {
			refund = &report.Cases[index]
		}
	}
	if refund == nil || refund.Status != compare.StatusRegressed || refund.BaselineRate != 1 || refund.CurrentRate != 0 {
		t.Fatalf("unexpected refund delta %+v", refund)
	}
	if len(refund.Assertions) != 2 {
		t.Fatalf("expected 2 assertion deltas, got %+v", refund.Assertions)
	}
	for _, assertion := range refund.Assertions {
		if assertion.Status != compare.StatusRegressed {
			t.Fatalf("expected regressed assertion, got %+v", assertion)
		}
	}

	status, body, _ := fixture.get(t, "/api/compare?baseline=ev_cur&current=ev_cur")
	if status != http.StatusBadRequest || !strings.Contains(string(body), "same run") {
		t.Fatalf("expected 400 for comparing a run with itself, got %d %s", status, body)
	}
	status, body, _ = fixture.get(t, "/api/compare?baseline=ev_base")
	if status != http.StatusBadRequest || !strings.Contains(string(body), "required") {
		t.Fatalf("expected 400 for missing selector, got %d %s", status, body)
	}
	status, body, _ = fixture.get(t, "/api/compare?baseline=ev_base&current=ev_missing")
	if status != http.StatusNotFound {
		t.Fatalf("expected 404 for missing current run, got %d %s", status, body)
	}
}

func TestViewerTraceEndpoints(t *testing.T) {
	fixture := newViewerFixture(t)

	var traces []store.Summary
	envelope := fixture.getData(t, "/api/traces?limit=2", &traces)
	if len(traces) != 2 || envelope.Meta == nil || envelope.Meta.Count != 2 {
		t.Fatalf("unexpected trace list %+v meta %+v", traces, envelope.Meta)
	}
	status, body, _ := fixture.get(t, "/api/traces?limit=0")
	if status != http.StatusBadRequest || !strings.Contains(string(body), "BAD_REQUEST") {
		t.Fatalf("expected 400 for zero limit, got %d %s", status, body)
	}

	var stored trace.Trace
	fixture.getData(t, "/api/traces/tr_record", &stored)
	if stored.ID != "tr_recorded" || len(stored.Spans) != 3 || stored.Spans[2].Name != "draft reply" {
		t.Fatalf("unexpected trace detail %+v", stored)
	}
	status, body, _ = fixture.get(t, "/api/traces/tr_missing")
	if status != http.StatusNotFound || !strings.Contains(string(body), "NOT_FOUND") {
		t.Fatalf("expected 404 for missing trace, got %d %s", status, body)
	}
	status, body, _ = fixture.get(t, "/api/unknown")
	if status != http.StatusNotFound || !strings.Contains(string(body), "NOT_FOUND") {
		t.Fatalf("expected JSON 404 for unknown API path, got %d %s", status, body)
	}
}

func TestViewerStaticAssetsAndSpaFallback(t *testing.T) {
	fixture := newViewerFixture(t)

	status, body, header := fixture.get(t, "/")
	if status != http.StatusOK || !strings.Contains(string(body), `<div id="root"></div>`) {
		t.Fatalf("expected viewer index, got %d %s", status, body)
	}
	if !strings.HasPrefix(header.Get("Content-Type"), "text/html") {
		t.Fatalf("unexpected index content type %q", header.Get("Content-Type"))
	}
	status, body, header = fixture.get(t, "/runs/ev_cur/cases/refund%20reply")
	if status != http.StatusOK || !strings.Contains(string(body), `<div id="root"></div>`) {
		t.Fatalf("expected SPA fallback to index, got %d %s", status, body)
	}
	if !strings.HasPrefix(header.Get("Content-Type"), "text/html") {
		t.Fatalf("unexpected fallback content type %q", header.Get("Content-Type"))
	}
	status, _, _ = fixture.get(t, "/assets/missing.js")
	if status != http.StatusNotFound {
		t.Fatalf("expected 404 for missing asset, got %d", status)
	}
}
