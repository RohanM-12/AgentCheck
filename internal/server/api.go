package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/RohanM-12/AgentCheck/internal/compare"
	"github.com/RohanM-12/AgentCheck/internal/score"
	"github.com/RohanM-12/AgentCheck/internal/store"
	"github.com/RohanM-12/AgentCheck/internal/trace"
)

const (
	defaultListLimit = 100
	maximumListLimit = 500
)

// Repository is the read surface the viewer API needs from storage.
type Repository interface {
	ListEvalFacets(ctx context.Context) (store.EvalFacets, error)
	ListEvalRuns(ctx context.Context, filter store.EvalFilter) ([]score.RunSummary, error)
	GetEvalRun(ctx context.Context, id string) (*score.Run, error)
	ResolveEvalRunID(ctx context.Context, prefix string) (string, error)
	ListTraces(ctx context.Context, limit int) ([]store.Summary, error)
	GetTrace(ctx context.Context, id string) (*trace.Trace, error)
	ResolveID(ctx context.Context, prefix string) (string, error)
}

type apiServer struct {
	repository Repository
}

type envelope struct {
	Data  any       `json:"data,omitempty"`
	Meta  *listMeta `json:"meta,omitempty"`
	Error *apiError `json:"error,omitempty"`
}

type listMeta struct {
	Count int `json:"count"`
	Limit int `json:"limit"`
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type runDetail struct {
	Run     *score.Run          `json:"run"`
	Summary score.RunSummary    `json:"summary"`
	Cases   []score.CaseSummary `json:"cases"`
}

type repeatDetail struct {
	Result        score.CaseResult   `json:"result"`
	Trace         *trace.Trace       `json:"trace,omitempty"`
	TraceError    string             `json:"trace_error,omitempty"`
	BaselineTrace *trace.Trace       `json:"baseline_trace,omitempty"`
	TraceDiff     *compare.TraceDiff `json:"trace_diff,omitempty"`
}

type caseDetail struct {
	RunID         string             `json:"run_id"`
	BaselineRunID string             `json:"baseline_run_id,omitempty"`
	Case          score.CaseSummary  `json:"case"`
	BaselineCase  *score.CaseSummary `json:"baseline_case,omitempty"`
	SourceTrace   *trace.Trace       `json:"source_trace,omitempty"`
	Repeats       []repeatDetail     `json:"repeats"`
}

func (s *apiServer) handleFacets(w http.ResponseWriter, r *http.Request) {
	facets, err := s.repository.ListEvalFacets(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	writeData(w, facets, nil)
}

func (s *apiServer) handleListRuns(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit := defaultListLimit
	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "limit must be a positive integer")
			return
		}
		limit = min(parsed, maximumListLimit)
	}
	runs, err := s.repository.ListEvalRuns(r.Context(), store.EvalFilter{
		Suite: strings.TrimSpace(query.Get("suite")),
		Tag:   strings.TrimSpace(query.Get("tag")),
		Limit: limit,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if runs == nil {
		runs = []score.RunSummary{}
	}
	writeData(w, runs, &listMeta{Count: len(runs), Limit: limit})
}

func (s *apiServer) handleGetRun(w http.ResponseWriter, r *http.Request) {
	id, err := s.resolveRunID(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRepositoryError(w, err)
		return
	}
	run, err := s.repository.GetEvalRun(r.Context(), id)
	if err != nil {
		writeRepositoryError(w, err)
		return
	}
	cases := run.CaseSummaries()
	if cases == nil {
		cases = []score.CaseSummary{}
	}
	writeData(w, runDetail{Run: run, Summary: run.Summary(), Cases: cases}, nil)
}

func (s *apiServer) handleGetCase(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	runID, err := s.resolveRunID(ctx, r.PathValue("id"))
	if err != nil {
		writeRepositoryError(w, err)
		return
	}
	run, err := s.repository.GetEvalRun(ctx, runID)
	if err != nil {
		writeRepositoryError(w, err)
		return
	}
	caseName := r.PathValue("caseName")
	var currentSummary *score.CaseSummary
	for _, summary := range run.CaseSummaries() {
		if summary.Name == caseName {
			copy := summary
			currentSummary = &copy
			break
		}
	}
	if currentSummary == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("case %q not found in run %s", caseName, run.ID))
		return
	}

	detail := caseDetail{
		RunID:   run.ID,
		Case:    *currentSummary,
		Repeats: make([]repeatDetail, 0),
	}
	if source, err := s.repository.GetTrace(ctx, currentSummary.TraceID); err == nil {
		detail.SourceTrace = source
	} else if !errors.Is(err, store.ErrTraceNotFound) {
		writeRepositoryError(w, err)
		return
	}

	var baselineRun *score.Run
	if rawBaseline := strings.TrimSpace(r.URL.Query().Get("baseline")); rawBaseline != "" {
		baselineID, err := s.resolveRunID(ctx, rawBaseline)
		if err != nil {
			writeRepositoryError(w, err)
			return
		}
		baselineRun, err = s.repository.GetEvalRun(ctx, baselineID)
		if err != nil {
			writeRepositoryError(w, err)
			return
		}
		detail.BaselineRunID = baselineRun.ID
		for _, summary := range baselineRun.CaseSummaries() {
			if summary.Name == caseName {
				copy := summary
				detail.BaselineCase = &copy
				break
			}
		}
	}

	for _, result := range run.Cases {
		if result.Name != caseName {
			continue
		}
		item := repeatDetail{Result: result}
		currentTrace, note, err := s.loadReplayTrace(ctx, result.ReplayedID, result.TraceID)
		if err != nil {
			writeRepositoryError(w, err)
			return
		}
		item.Trace = currentTrace
		item.TraceError = note
		if baselineRun != nil {
			if baselineResult, ok := findCaseRepeat(baselineRun, caseName, result.Repeat); ok {
				baselineTrace, _, err := s.loadReplayTrace(ctx, baselineResult.ReplayedID, baselineResult.TraceID)
				if err != nil {
					writeRepositoryError(w, err)
					return
				}
				item.BaselineTrace = baselineTrace
				if baselineTrace != nil && currentTrace != nil {
					item.TraceDiff = compare.DiffTraces(baselineTrace, currentTrace)
				}
			}
		}
		detail.Repeats = append(detail.Repeats, item)
	}
	writeData(w, detail, nil)
}

func (s *apiServer) handleCompare(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	query := r.URL.Query()
	baselineRef := strings.TrimSpace(query.Get("baseline"))
	currentRef := strings.TrimSpace(query.Get("current"))
	if baselineRef == "" || currentRef == "" {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "baseline and current run references are required")
		return
	}
	baselineID, err := s.resolveRunID(ctx, baselineRef)
	if err != nil {
		writeRepositoryError(w, err)
		return
	}
	currentID, err := s.resolveRunID(ctx, currentRef)
	if err != nil {
		writeRepositoryError(w, err)
		return
	}
	baseline, err := s.repository.GetEvalRun(ctx, baselineID)
	if err != nil {
		writeRepositoryError(w, err)
		return
	}
	current, err := s.repository.GetEvalRun(ctx, currentID)
	if err != nil {
		writeRepositoryError(w, err)
		return
	}
	report, err := compare.Compare(baseline, current)
	if err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	writeData(w, report, nil)
}

func (s *apiServer) handleListTraces(w http.ResponseWriter, r *http.Request) {
	limit := defaultListLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "limit must be a positive integer")
			return
		}
		limit = min(parsed, maximumListLimit)
	}
	traces, err := s.repository.ListTraces(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if traces == nil {
		traces = []store.Summary{}
	}
	writeData(w, traces, &listMeta{Count: len(traces), Limit: limit})
}

func (s *apiServer) handleGetTrace(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := s.repository.ResolveID(ctx, r.PathValue("id"))
	if err != nil {
		writeRepositoryError(w, err)
		return
	}
	stored, err := s.repository.GetTrace(ctx, id)
	if err != nil {
		writeRepositoryError(w, err)
		return
	}
	if stored.Spans == nil {
		stored.Spans = []trace.Span{}
	}
	writeData(w, stored, nil)
}

func (s *apiServer) handleNotFound(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown API endpoint")
}

func (s *apiServer) resolveRunID(ctx context.Context, reference string) (string, error) {
	id, err := s.repository.ResolveEvalRunID(ctx, reference)
	if err == nil {
		return id, nil
	}
	if errors.Is(err, store.ErrEvalRunNotFound) {
		return "", err
	}
	return "", err
}

func (s *apiServer) loadReplayTrace(ctx context.Context, replayedID, recordedID string) (*trace.Trace, string, error) {
	if replayedID != "" {
		replayed, err := s.repository.GetTrace(ctx, replayedID)
		if err == nil {
			return replayed, "", nil
		}
		if !errors.Is(err, store.ErrTraceNotFound) {
			return nil, "", err
		}
	}
	if recordedID != "" {
		recorded, err := s.repository.GetTrace(ctx, recordedID)
		if err == nil {
			if replayedID != "" {
				return recorded, fmt.Sprintf("replayed trace %s is not stored; showing the recorded trace", replayedID), nil
			}
			return recorded, "", nil
		}
		if !errors.Is(err, store.ErrTraceNotFound) {
			return nil, "", err
		}
	}
	ids := make([]string, 0, 2)
	if replayedID != "" {
		ids = append(ids, replayedID)
	}
	if recordedID != "" && recordedID != replayedID {
		ids = append(ids, recordedID)
	}
	return nil, "no stored trace for " + strings.Join(ids, " or "), nil
}

func findCaseRepeat(run *score.Run, name string, repeat int) (score.CaseResult, bool) {
	var fallback score.CaseResult
	foundFallback := false
	for _, result := range run.Cases {
		if result.Name != name {
			continue
		}
		if result.Repeat == repeat {
			return result, true
		}
		if !foundFallback {
			fallback = result
			foundFallback = true
		}
	}
	return fallback, foundFallback
}

func writeData(w http.ResponseWriter, data any, meta *listMeta) {
	writeJSON(w, http.StatusOK, envelope{Data: data, Meta: meta})
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, envelope{Error: &apiError{Code: code, Message: message}})
}

func writeJSON(w http.ResponseWriter, status int, payload envelope) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeRepositoryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrEvalRunNotFound), errors.Is(err, store.ErrTraceNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, store.ErrAmbiguousEvalRun), errors.Is(err, store.ErrAmbiguousTrace):
		writeError(w, http.StatusBadRequest, "AMBIGUOUS_ID", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
	}
}
