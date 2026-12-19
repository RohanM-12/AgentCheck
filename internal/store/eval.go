package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/RohanM-12/AgentCheck/internal/score"
)

// EvalFilter narrows eval run listings.
type EvalFilter struct {
	Suite string
	Tag   string
	Limit int
}

// EvalFacets lists the distinct suites and tags stored across eval runs.
type EvalFacets struct {
	Suites []string `json:"suites"`
	Tags   []string `json:"tags"`
}

var (
	// ErrEvalRunNotFound is returned when no stored eval run matches an identifier.
	ErrEvalRunNotFound = errors.New("eval run not found")

	// ErrAmbiguousEvalRun is returned when a run id prefix matches more than one run.
	ErrAmbiguousEvalRun = errors.New("eval run prefix is ambiguous")
)

// SaveEvalRun writes a run with its case results atomically. Re-saving the same
// run id replaces the previous case rows.
func (r *Repository) SaveEvalRun(ctx context.Context, run *score.Run) error {
	if run == nil {
		return errors.New("save eval run: run is required")
	}
	if strings.TrimSpace(run.ID) == "" {
		return errors.New("save eval run: id is required")
	}
	if strings.TrimSpace(run.Suite) == "" {
		return errors.New("save eval run: suite is required")
	}
	if len(run.Cases) == 0 {
		return fmt.Errorf("save eval run %s: at least one case result is required", run.ID)
	}

	summary := run.Summary()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin save eval run: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO eval_runs (
			id, suite_name, model, tag, started_at, ended_at,
			cases, passed_cases, failed_cases, repeats, passed_repeats,
			pass_rate, cost_usd, unpriced, suite_yaml, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			suite_name = excluded.suite_name,
			model = excluded.model,
			tag = excluded.tag,
			started_at = excluded.started_at,
			ended_at = excluded.ended_at,
			cases = excluded.cases,
			passed_cases = excluded.passed_cases,
			failed_cases = excluded.failed_cases,
			repeats = excluded.repeats,
			passed_repeats = excluded.passed_repeats,
			pass_rate = excluded.pass_rate,
			cost_usd = excluded.cost_usd,
			unpriced = excluded.unpriced,
			suite_yaml = excluded.suite_yaml`,
		run.ID,
		run.Suite,
		run.Model,
		nullableText(run.Tag),
		run.StartedAt.UTC().Format(timeLayout),
		run.EndedAt.UTC().Format(timeLayout),
		summary.Cases,
		summary.PassedCases,
		summary.FailedCases,
		summary.Repeats,
		summary.PassedRepeats,
		summary.PassRate,
		summary.CostUSD,
		boolInt(summary.Unpriced),
		run.SuiteYAML,
		time.Now().UTC().Format(timeLayout),
	)
	if err != nil {
		return fmt.Errorf("save eval run %s: %w", run.ID, err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM eval_cases WHERE run_id = ?`, run.ID); err != nil {
		return fmt.Errorf("replace eval cases for %s: %w", run.ID, err)
	}

	statement, err := tx.PrepareContext(ctx, `
		INSERT INTO eval_cases (
			run_id, case_name, case_index, repeat_index, trace_id, replayed_id,
			passed, cost_usd, unpriced, duration_ms, expected_assertions, error, assertions
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("prepare eval case insert: %w", err)
	}
	defer statement.Close()

	caseIndexes := make(map[string]int)
	nextIndex := 0
	for _, result := range run.Cases {
		caseIndex, seen := caseIndexes[result.Name]
		if !seen {
			caseIndex = nextIndex
			caseIndexes[result.Name] = caseIndex
			nextIndex++
		}
		assertions := result.Assertions
		if assertions == nil {
			assertions = []score.AssertionResult{}
		}
		encoded, err := json.Marshal(assertions)
		if err != nil {
			return fmt.Errorf("encode assertions for %s/%s: %w", run.ID, result.Name, err)
		}
		if _, err := statement.ExecContext(ctx,
			run.ID,
			result.Name,
			caseIndex,
			result.Repeat,
			result.TraceID,
			nullableText(result.ReplayedID),
			boolInt(result.Passed),
			result.CostUSD,
			boolInt(result.Unpriced),
			result.DurationMS,
			result.ExpectedAssertions,
			result.Error,
			string(encoded),
		); err != nil {
			return fmt.Errorf("save eval case %s/%s repeat %d: %w", run.ID, result.Name, result.Repeat, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit eval run %s: %w", run.ID, err)
	}
	return nil
}

// GetEvalRun loads a stored evaluation with its case results and assertions.
func (r *Repository) GetEvalRun(ctx context.Context, id string) (*score.Run, error) {
	var (
		run       score.Run
		tag       sql.NullString
		startedAt string
		endedAt   string
	)
	err := r.db.QueryRowContext(ctx, `
		SELECT id, suite_name, model, tag, started_at, ended_at, suite_yaml
		FROM eval_runs WHERE id = ?`, id,
	).Scan(&run.ID, &run.Suite, &run.Model, &tag, &startedAt, &endedAt, &run.SuiteYAML)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrEvalRunNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("load eval run %s: %w", id, err)
	}
	run.Tag = tag.String
	run.StartedAt, err = parseTime(startedAt)
	if err != nil {
		return nil, fmt.Errorf("parse eval run %s start: %w", id, err)
	}
	run.EndedAt, err = parseTime(endedAt)
	if err != nil {
		return nil, fmt.Errorf("parse eval run %s end: %w", id, err)
	}

	rows, err := r.db.QueryContext(ctx, `
		SELECT case_name, repeat_index, trace_id, replayed_id,
			passed, cost_usd, unpriced, duration_ms, expected_assertions, error, assertions
		FROM eval_cases WHERE run_id = ? ORDER BY case_index, repeat_index`, id)
	if err != nil {
		return nil, fmt.Errorf("load eval cases for %s: %w", id, err)
	}
	defer rows.Close()

	for rows.Next() {
		result, err := scanEvalCase(rows)
		if err != nil {
			return nil, fmt.Errorf("load eval cases for %s: %w", id, err)
		}
		run.Cases = append(run.Cases, result)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load eval cases for %s: %w", id, err)
	}
	return &run, nil
}

func scanEvalCase(row rowScanner) (score.CaseResult, error) {
	var (
		result     score.CaseResult
		replayedID sql.NullString
		passed     int
		unpriced   int
		assertions string
	)
	if err := row.Scan(
		&result.Name,
		&result.Repeat,
		&result.TraceID,
		&replayedID,
		&passed,
		&result.CostUSD,
		&unpriced,
		&result.DurationMS,
		&result.ExpectedAssertions,
		&result.Error,
		&assertions,
	); err != nil {
		return score.CaseResult{}, err
	}
	result.ReplayedID = replayedID.String
	result.Passed = passed != 0
	result.Unpriced = unpriced != 0
	if err := json.Unmarshal([]byte(assertions), &result.Assertions); err != nil {
		return score.CaseResult{}, fmt.Errorf("decode assertions for %s repeat %d: %w", result.Name, result.Repeat, err)
	}
	if result.Assertions == nil {
		result.Assertions = []score.AssertionResult{}
	}
	return result, nil
}

// ListEvalRuns returns run summaries, newest first.
func (r *Repository) ListEvalRuns(ctx context.Context, filter EvalFilter) ([]score.RunSummary, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, suite_name, model, COALESCE(tag, ''), started_at, ended_at,
			cases, passed_cases, failed_cases, repeats, passed_repeats,
			pass_rate, cost_usd, unpriced
		FROM eval_runs
		WHERE (? = '' OR suite_name = ?) AND (? = '' OR tag = ?)
		ORDER BY started_at DESC, id DESC
		LIMIT ?`,
		filter.Suite, filter.Suite, filter.Tag, filter.Tag, limit)
	if err != nil {
		return nil, fmt.Errorf("list eval runs: %w", err)
	}
	defer rows.Close()

	summaries := make([]score.RunSummary, 0, limit)
	for rows.Next() {
		var (
			summary   score.RunSummary
			startedAt string
			endedAt   string
			unpriced  int
		)
		if err := rows.Scan(
			&summary.ID,
			&summary.Suite,
			&summary.Model,
			&summary.Tag,
			&startedAt,
			&endedAt,
			&summary.Cases,
			&summary.PassedCases,
			&summary.FailedCases,
			&summary.Repeats,
			&summary.PassedRepeats,
			&summary.PassRate,
			&summary.CostUSD,
			&unpriced,
		); err != nil {
			return nil, fmt.Errorf("list eval runs: %w", err)
		}
		summary.Unpriced = unpriced != 0
		if summary.StartedAt, err = parseTime(startedAt); err != nil {
			return nil, fmt.Errorf("parse eval run %s start: %w", summary.ID, err)
		}
		if summary.EndedAt, err = parseTime(endedAt); err != nil {
			return nil, fmt.Errorf("parse eval run %s end: %w", summary.ID, err)
		}
		summaries = append(summaries, summary)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list eval runs: %w", err)
	}
	return summaries, nil
}

// ListEvalFacets returns the sorted distinct suites and non-empty tags of stored runs.
func (r *Repository) ListEvalFacets(ctx context.Context) (EvalFacets, error) {
	facets := EvalFacets{Suites: []string{}, Tags: []string{}}
	suites, err := r.evalColumn(ctx, `SELECT DISTINCT suite_name FROM eval_runs ORDER BY suite_name`)
	if err != nil {
		return facets, err
	}
	tags, err := r.evalColumn(ctx, `SELECT DISTINCT tag FROM eval_runs WHERE tag IS NOT NULL AND tag <> '' ORDER BY tag`)
	if err != nil {
		return facets, err
	}
	return EvalFacets{Suites: suites, Tags: tags}, nil
}

func (r *Repository) evalColumn(ctx context.Context, query string) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list eval facets: %w", err)
	}
	defer rows.Close()
	values := make([]string, 0)
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, fmt.Errorf("scan eval facet: %w", err)
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list eval facets: %w", err)
	}
	return values, nil
}

// LatestEvalRun returns the newest matching run with its case results.
func (r *Repository) LatestEvalRun(ctx context.Context, suite, tag string) (*score.Run, error) {
	runs, err := r.ListEvalRuns(ctx, EvalFilter{Suite: suite, Tag: tag, Limit: 1})
	if err != nil {
		return nil, err
	}
	if len(runs) == 0 {
		return nil, ErrEvalRunNotFound
	}
	return r.GetEvalRun(ctx, runs[0].ID)
}

// ResolveEvalRunID expands a run id or unique id prefix into a full id.
func (r *Repository) ResolveEvalRunID(ctx context.Context, prefix string) (string, error) {
	var id string
	err := r.db.QueryRowContext(ctx, `SELECT id FROM eval_runs WHERE id = ?`, prefix).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("resolve eval run %s: %w", prefix, err)
	}

	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix)
	rows, err := r.db.QueryContext(ctx,
		`SELECT id FROM eval_runs WHERE id LIKE ? ESCAPE '\' ORDER BY id LIMIT 2`,
		escaped+"%")
	if err != nil {
		return "", fmt.Errorf("resolve eval run %s: %w", prefix, err)
	}
	defer rows.Close()

	matches := make([]string, 0, 2)
	for rows.Next() {
		var match string
		if err := rows.Scan(&match); err != nil {
			return "", fmt.Errorf("resolve eval run %s: %w", prefix, err)
		}
		matches = append(matches, match)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("resolve eval run %s: %w", prefix, err)
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("%w: %s", ErrEvalRunNotFound, prefix)
	case 1:
		return matches[0], nil
	default:
		return "", fmt.Errorf("%w: %s matches %s and more", ErrAmbiguousEvalRun, prefix, matches[0])
	}
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}
