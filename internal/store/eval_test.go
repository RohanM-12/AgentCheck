package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/RohanM-12/AgentCheck/internal/score"
)

func sampleEvalRun(id, suite, tag string, started time.Time) *score.Run {
	return &score.Run{
		ID:        id,
		Suite:     suite,
		Model:     "claude-sonnet-4-5",
		Tag:       tag,
		StartedAt: started,
		EndedAt:   started.Add(2 * time.Second),
		SuiteYAML: "name: " + suite + "\n",
		Cases: []score.CaseResult{
			{
				Name:       "refund confirmed",
				TraceID:    "tr_a",
				ReplayedID: "rp_a",
				Repeat:     1,
				Passed:     true,
				CostUSD:    0.012,
				DurationMS: 2360,
				Assertions: []score.AssertionResult{
					{Type: "contains", Target: "output", Passed: true, Message: "output contains \"refund\""},
					{Type: "llm_judge", Target: "output", Passed: true, Score: 0.9, Model: "gpt-4o-mini", Cached: true, Message: "judge scored 0.90"},
				},
			},
			{
				Name:       "refund confirmed",
				TraceID:    "tr_a",
				ReplayedID: "rp_b",
				Repeat:     2,
				Passed:     false,
				CostUSD:    0.013,
				DurationMS: 2500,
				Assertions: []score.AssertionResult{
					{Type: "contains", Target: "output", Passed: false, Message: "output does not contain \"refund\""},
				},
			},
			{
				Name:       "apology offered",
				TraceID:    "tr_b",
				ReplayedID: "",
				Repeat:     1,
				Passed:     false,
				Unpriced:   true,
				Error:      "provider unavailable",
				Assertions: []score.AssertionResult{},
			},
		},
	}
}

func TestSaveAndGetEvalRunRoundTrip(t *testing.T) {
	repository := openTestRepository(t)
	ctx := context.Background()
	original := sampleEvalRun("ev_roundtrip", "support triage", "pr-1", time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC))
	if err := repository.SaveEvalRun(ctx, original); err != nil {
		t.Fatalf("save eval run: %v", err)
	}

	loaded, err := repository.GetEvalRun(ctx, original.ID)
	if err != nil {
		t.Fatalf("get eval run: %v", err)
	}
	if loaded.Suite != original.Suite || loaded.Model != original.Model || loaded.Tag != original.Tag {
		t.Fatalf("header mismatch: %+v", loaded)
	}
	if loaded.SuiteYAML != original.SuiteYAML {
		t.Fatalf("suite yaml mismatch: %q", loaded.SuiteYAML)
	}
	if !loaded.StartedAt.Equal(original.StartedAt) || !loaded.EndedAt.Equal(original.EndedAt) {
		t.Fatalf("time mismatch: %+v", loaded)
	}
	if len(loaded.Cases) != 3 {
		t.Fatalf("expected 3 case results, got %d", len(loaded.Cases))
	}
	if loaded.Cases[0].Name != "refund confirmed" || loaded.Cases[0].Repeat != 1 || !loaded.Cases[0].Passed {
		t.Fatalf("unexpected first case: %+v", loaded.Cases[0])
	}
	if loaded.Cases[1].Repeat != 2 || loaded.Cases[1].Passed {
		t.Fatalf("unexpected second case: %+v", loaded.Cases[1])
	}
	if loaded.Cases[2].Name != "apology offered" || !loaded.Cases[2].Unpriced || loaded.Cases[2].Error != "provider unavailable" {
		t.Fatalf("unexpected third case: %+v", loaded.Cases[2])
	}
	if len(loaded.Cases[0].Assertions) != 2 {
		t.Fatalf("expected 2 assertions, got %d", len(loaded.Cases[0].Assertions))
	}
	judge := loaded.Cases[0].Assertions[1]
	if judge.Type != "llm_judge" || judge.Score != 0.9 || !judge.Cached || judge.Model != "gpt-4o-mini" {
		t.Fatalf("judge assertion not preserved: %+v", judge)
	}
	if loaded.Cases[2].Assertions == nil {
		t.Fatal("empty assertion list should roundtrip as an empty slice")
	}

	summary := loaded.Summary()
	if summary.Cases != 2 || summary.PassedCases != 0 || summary.Repeats != 3 || summary.PassedRepeats != 1 {
		t.Fatalf("unexpected summary %+v", summary)
	}
	if summary.CostUSD != 0.025 || !summary.Unpriced {
		t.Fatalf("unexpected summary cost/unpriced %+v", summary)
	}
}

func TestSaveEvalRunReplacesCases(t *testing.T) {
	repository := openTestRepository(t)
	ctx := context.Background()
	run := sampleEvalRun("ev_replace", "suite", "", time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC))
	if err := repository.SaveEvalRun(ctx, run); err != nil {
		t.Fatalf("first save: %v", err)
	}
	run.Cases = run.Cases[:1]
	run.Tag = "retagged"
	if err := repository.SaveEvalRun(ctx, run); err != nil {
		t.Fatalf("second save: %v", err)
	}
	loaded, err := repository.GetEvalRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if len(loaded.Cases) != 1 || loaded.Tag != "retagged" {
		t.Fatalf("expected replaced cases and tag, got %+v", loaded)
	}
}

func TestSaveEvalRunValidation(t *testing.T) {
	repository := openTestRepository(t)
	ctx := context.Background()
	if err := repository.SaveEvalRun(ctx, nil); err == nil {
		t.Fatal("expected nil run error")
	}
	if err := repository.SaveEvalRun(ctx, &score.Run{Suite: "s", Cases: []score.CaseResult{{Name: "c"}}}); err == nil {
		t.Fatal("expected missing id error")
	}
	if err := repository.SaveEvalRun(ctx, &score.Run{ID: "ev_x", Cases: []score.CaseResult{{Name: "c"}}}); err == nil {
		t.Fatal("expected missing suite error")
	}
	if err := repository.SaveEvalRun(ctx, &score.Run{ID: "ev_x", Suite: "s"}); err == nil {
		t.Fatal("expected missing cases error")
	}
}

func TestListAndLatestEvalRuns(t *testing.T) {
	repository := openTestRepository(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	runs := []*score.Run{
		sampleEvalRun("ev_first", "support triage", "main", base),
		sampleEvalRun("ev_second", "support triage", "pr-1", base.Add(time.Minute)),
		sampleEvalRun("ev_other", "refunds", "main", base.Add(2*time.Minute)),
		sampleEvalRun("ev_third", "support triage", "main", base.Add(3*time.Minute)),
	}
	for _, run := range runs {
		if err := repository.SaveEvalRun(ctx, run); err != nil {
			t.Fatalf("save %s: %v", run.ID, err)
		}
	}

	all, err := repository.ListEvalRuns(ctx, EvalFilter{})
	if err != nil {
		t.Fatalf("list all: %v", err)
	}
	if len(all) != 4 || all[0].ID != "ev_third" || all[3].ID != "ev_first" {
		t.Fatalf("unexpected ordering: %+v", all)
	}
	if all[0].Suite != "support triage" || all[0].Tag != "main" || all[0].Cases != 2 || all[0].PassedCases != 0 {
		t.Fatalf("unexpected summary fields: %+v", all[0])
	}
	if all[0].PassRate != 1.0/3.0 {
		t.Fatalf("unexpected pass rate %v", all[0].PassRate)
	}

	bySuite, err := repository.ListEvalRuns(ctx, EvalFilter{Suite: "support triage", Limit: 2})
	if err != nil {
		t.Fatalf("list by suite: %v", err)
	}
	if len(bySuite) != 2 || bySuite[0].ID != "ev_third" || bySuite[1].ID != "ev_second" {
		t.Fatalf("unexpected suite filter: %+v", bySuite)
	}

	byTag, err := repository.ListEvalRuns(ctx, EvalFilter{Tag: "main"})
	if err != nil {
		t.Fatalf("list by tag: %v", err)
	}
	if len(byTag) != 3 {
		t.Fatalf("expected 3 runs tagged main, got %d", len(byTag))
	}
	for _, summary := range byTag {
		if summary.Tag != "main" {
			t.Fatalf("unexpected tag %q", summary.Tag)
		}
	}

	latest, err := repository.LatestEvalRun(ctx, "support triage", "main")
	if err != nil {
		t.Fatalf("latest: %v", err)
	}
	if latest.ID != "ev_third" || len(latest.Cases) != 3 {
		t.Fatalf("unexpected latest run %+v", latest)
	}

	if _, err := repository.LatestEvalRun(ctx, "missing", ""); !errors.Is(err, ErrEvalRunNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestResolveEvalRunID(t *testing.T) {
	repository := openTestRepository(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	for _, id := range []string{"ev_aaa111", "ev_aaa222", "ev_bbb333"} {
		if err := repository.SaveEvalRun(ctx, sampleEvalRun(id, "s", "", base)); err != nil {
			t.Fatalf("save %s: %v", id, err)
		}
	}

	if got, err := repository.ResolveEvalRunID(ctx, "ev_bbb"); err != nil || got != "ev_bbb333" {
		t.Fatalf("prefix resolve = %q, %v", got, err)
	}
	if _, err := repository.ResolveEvalRunID(ctx, "ev_aaa"); !errors.Is(err, ErrAmbiguousEvalRun) {
		t.Fatalf("expected ambiguous, got %v", err)
	}
	if _, err := repository.ResolveEvalRunID(ctx, "ev_missing"); !errors.Is(err, ErrEvalRunNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestEvalCaseCascadeDelete(t *testing.T) {
	repository := openTestRepository(t)
	ctx := context.Background()
	run := sampleEvalRun("ev_cascade", "s", "", time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC))
	if err := repository.SaveEvalRun(ctx, run); err != nil {
		t.Fatalf("save: %v", err)
	}
	if _, err := repository.DB().Exec(`DELETE FROM eval_runs WHERE id = ?`, run.ID); err != nil {
		t.Fatalf("delete run: %v", err)
	}
	var remaining int
	if err := repository.DB().QueryRow(`SELECT COUNT(*) FROM eval_cases WHERE run_id = ?`, run.ID).Scan(&remaining); err != nil {
		t.Fatalf("count cases: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("expected cascade delete, %d rows remain", remaining)
	}
}

func TestListEvalFacets(t *testing.T) {
	repository := openTestRepository(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	for _, run := range []*score.Run{
		sampleEvalRun("ev_f1", "beta", "main", base),
		sampleEvalRun("ev_f2", "alpha", "pr-1", base.Add(time.Minute)),
		sampleEvalRun("ev_f3", "alpha", "", base.Add(2*time.Minute)),
		sampleEvalRun("ev_f4", "beta", "main", base.Add(3*time.Minute)),
	} {
		if err := repository.SaveEvalRun(ctx, run); err != nil {
			t.Fatalf("save %s: %v", run.ID, err)
		}
	}
	facets, err := repository.ListEvalFacets(ctx)
	if err != nil {
		t.Fatalf("facets: %v", err)
	}
	if len(facets.Suites) != 2 || facets.Suites[0] != "alpha" || facets.Suites[1] != "beta" {
		t.Fatalf("unexpected suites %v", facets.Suites)
	}
	if len(facets.Tags) != 2 || facets.Tags[0] != "main" || facets.Tags[1] != "pr-1" {
		t.Fatalf("unexpected tags %v", facets.Tags)
	}
	empty := openTestRepository(t)
	if facets, err := empty.ListEvalFacets(ctx); err != nil || len(facets.Suites) != 0 || len(facets.Tags) != 0 || facets.Suites == nil || facets.Tags == nil {
		t.Fatalf("unexpected empty facets %+v err %v", facets, err)
	}
}
