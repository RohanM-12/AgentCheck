package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/RohanM-12/AgentCheck/internal/trace"
)

const timeLayout = time.RFC3339Nano

// Summary is the compact row the list command prints.
type Summary struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	StartedAt     time.Time         `json:"started_at"`
	EndedAt       *time.Time        `json:"ended_at,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	SourceTraceID string            `json:"source_trace_id,omitempty"`
	Model         string            `json:"model,omitempty"`
	CostUSD       float64           `json:"cost_usd"`
	Spans         int               `json:"spans"`
	TokensIn      int               `json:"tokens_in"`
	TokensOut     int               `json:"tokens_out"`
	Failures      int               `json:"failures"`
	LatencyMS     int64             `json:"latency_ms"`
}

// Duration reports the wall-clock length stored for the run.
func (s Summary) Duration() time.Duration {
	if s.EndedAt != nil && !s.EndedAt.IsZero() {
		return s.EndedAt.Sub(s.StartedAt)
	}
	return time.Duration(s.LatencyMS) * time.Millisecond
}

// SaveTrace writes a trace and its spans atomically. Re-saving the same trace id
// replaces the previous spans, which keeps ingest idempotent.
func (r *Repository) SaveTrace(ctx context.Context, t *trace.Trace) error {
	if err := t.Validate(); err != nil {
		return fmt.Errorf("save trace %s: %w", t.ID, err)
	}
	metadata, err := json.Marshal(t.Metadata)
	if err != nil {
		return fmt.Errorf("encode trace metadata: %w", err)
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin save trace: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO traces (id, name, started_at, ended_at, metadata, source_trace_id, model, cost_usd, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			started_at = excluded.started_at,
			ended_at = excluded.ended_at,
			metadata = excluded.metadata,
			source_trace_id = excluded.source_trace_id,
			model = excluded.model,
			cost_usd = excluded.cost_usd`,
		t.ID,
		t.Name,
		t.StartedAt.UTC().Format(timeLayout),
		formatOptionalTime(t.EndedAt),
		string(metadata),
		nullableText(t.SourceTraceID),
		nullableText(t.Model),
		t.CostUSD,
		time.Now().UTC().Format(timeLayout),
	)
	if err != nil {
		return fmt.Errorf("save trace %s: %w", t.ID, err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM spans WHERE trace_id = ?`, t.ID); err != nil {
		return fmt.Errorf("replace spans for %s: %w", t.ID, err)
	}

	statement, err := tx.PrepareContext(ctx, `
		INSERT INTO spans (id, trace_id, parent_id, kind, name, input, output,
			tokens_in, tokens_out, latency_ms, error, started_at, position)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("prepare span insert: %w", err)
	}
	defer statement.Close()

	for position, span := range t.Spans {
		_, err := statement.ExecContext(ctx,
			span.ID,
			t.ID,
			nullableText(span.ParentID),
			string(span.Kind),
			span.Name,
			nullableJSON(span.Input),
			nullableJSON(span.Output),
			span.TokensIn,
			span.TokensOut,
			span.LatencyMS,
			span.Error,
			formatOptionalTime(span.StartedAt),
			position,
		)
		if err != nil {
			return fmt.Errorf("save span %s: %w", span.ID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit trace %s: %w", t.ID, err)
	}
	return nil
}

// GetTrace loads a trace with all spans in their recorded order.
func (r *Repository) GetTrace(ctx context.Context, id string) (*trace.Trace, error) {
	var (
		stored    trace.Trace
		startedAt string
		endedAt   sql.NullString
		metadata  string
		sourceID  sql.NullString
		model     sql.NullString
	)
	err := r.db.QueryRowContext(ctx, `
		SELECT id, name, started_at, ended_at, metadata, source_trace_id, model, cost_usd
		FROM traces WHERE id = ?`, id,
	).Scan(&stored.ID, &stored.Name, &startedAt, &endedAt, &metadata, &sourceID, &model, &stored.CostUSD)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrTraceNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("load trace %s: %w", id, err)
	}

	stored.SourceTraceID = sourceID.String
	stored.Model = model.String
	stored.StartedAt, err = parseTime(startedAt)
	if err != nil {
		return nil, fmt.Errorf("parse trace %s start: %w", id, err)
	}
	stored.EndedAt, err = parseOptionalTime(endedAt)
	if err != nil {
		return nil, fmt.Errorf("parse trace %s end: %w", id, err)
	}
	if err := json.Unmarshal([]byte(metadata), &stored.Metadata); err != nil {
		return nil, fmt.Errorf("decode trace %s metadata: %w", id, err)
	}

	rows, err := r.db.QueryContext(ctx, `
		SELECT id, parent_id, kind, name, input, output,
			tokens_in, tokens_out, latency_ms, error, started_at
		FROM spans WHERE trace_id = ? ORDER BY position`, id)
	if err != nil {
		return nil, fmt.Errorf("load spans for %s: %w", id, err)
	}
	defer rows.Close()

	for rows.Next() {
		span, err := scanSpan(rows)
		if err != nil {
			return nil, fmt.Errorf("load spans for %s: %w", id, err)
		}
		stored.Spans = append(stored.Spans, span)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load spans for %s: %w", id, err)
	}
	return &stored, nil
}

// ListTraces returns the most recent traces first. A limit of zero or less uses
// the default page size.
func (r *Repository) ListTraces(ctx context.Context, limit int) ([]Summary, error) {
	if limit <= 0 {
		limit = 50
	}
	return r.listTraceSummaries(ctx, limit)
}

// ListAllTraces returns every stored trace summary, newest first, without a limit.
func (r *Repository) ListAllTraces(ctx context.Context) ([]Summary, error) {
	return r.listTraceSummaries(ctx, 0)
}

func (r *Repository) listTraceSummaries(ctx context.Context, limit int) ([]Summary, error) {
	query := `
		SELECT t.id, t.name, t.started_at, t.ended_at, t.metadata,
			t.source_trace_id, t.model, t.cost_usd,
			COUNT(s.id),
			COALESCE(SUM(s.tokens_in), 0),
			COALESCE(SUM(s.tokens_out), 0),
			COALESCE(SUM(CASE WHEN s.error <> '' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(s.latency_ms), 0)
		FROM traces t
		LEFT JOIN spans s ON s.trace_id = t.id
		GROUP BY t.id
		ORDER BY t.started_at DESC, t.id`
	args := make([]any, 0, 1)
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list traces: %w", err)
	}
	defer rows.Close()

	capacity := 50
	if limit > 0 {
		capacity = limit
	}
	summaries := make([]Summary, 0, capacity)
	for rows.Next() {
		var (
			summary   Summary
			startedAt string
			endedAt   sql.NullString
			metadata  string
			sourceID  sql.NullString
			model     sql.NullString
		)
		if err := rows.Scan(
			&summary.ID,
			&summary.Name,
			&startedAt,
			&endedAt,
			&metadata,
			&sourceID,
			&model,
			&summary.CostUSD,
			&summary.Spans,
			&summary.TokensIn,
			&summary.TokensOut,
			&summary.Failures,
			&summary.LatencyMS,
		); err != nil {
			return nil, fmt.Errorf("list traces: %w", err)
		}
		summary.SourceTraceID = sourceID.String
		summary.Model = model.String
		if summary.StartedAt, err = parseTime(startedAt); err != nil {
			return nil, fmt.Errorf("parse trace %s start: %w", summary.ID, err)
		}
		if summary.EndedAt, err = parseOptionalTime(endedAt); err != nil {
			return nil, fmt.Errorf("parse trace %s end: %w", summary.ID, err)
		}
		if err := json.Unmarshal([]byte(metadata), &summary.Metadata); err != nil {
			return nil, fmt.Errorf("decode trace %s metadata: %w", summary.ID, err)
		}
		summaries = append(summaries, summary)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list traces: %w", err)
	}
	return summaries, nil
}

// ResolveID expands a trace id or a unique id prefix into a full id.
func (r *Repository) ResolveID(ctx context.Context, prefix string) (string, error) {
	var id string
	err := r.db.QueryRowContext(ctx, `SELECT id FROM traces WHERE id = ?`, prefix).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("resolve trace %s: %w", prefix, err)
	}

	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix)
	rows, err := r.db.QueryContext(ctx,
		`SELECT id FROM traces WHERE id LIKE ? ESCAPE '\' ORDER BY id LIMIT 2`,
		escaped+"%")
	if err != nil {
		return "", fmt.Errorf("resolve trace %s: %w", prefix, err)
	}
	defer rows.Close()

	matches := make([]string, 0, 2)
	for rows.Next() {
		var match string
		if err := rows.Scan(&match); err != nil {
			return "", fmt.Errorf("resolve trace %s: %w", prefix, err)
		}
		matches = append(matches, match)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("resolve trace %s: %w", prefix, err)
	}

	switch len(matches) {
	case 0:
		return "", fmt.Errorf("%w: %s", ErrTraceNotFound, prefix)
	case 1:
		return matches[0], nil
	default:
		return "", fmt.Errorf("%w: %s matches %s and more", ErrAmbiguousTrace, prefix, matches[0])
	}
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSpan(row rowScanner) (trace.Span, error) {
	var (
		span      trace.Span
		parentID  sql.NullString
		kind      string
		input     []byte
		output    []byte
		startedAt sql.NullString
	)
	if err := row.Scan(
		&span.ID,
		&parentID,
		&kind,
		&span.Name,
		&input,
		&output,
		&span.TokensIn,
		&span.TokensOut,
		&span.LatencyMS,
		&span.Error,
		&startedAt,
	); err != nil {
		return trace.Span{}, err
	}
	span.ParentID = parentID.String
	span.Kind = trace.Kind(kind)
	span.Input = json.RawMessage(input)
	span.Output = json.RawMessage(output)

	parsedStart, err := parseOptionalTime(startedAt)
	if err != nil {
		return trace.Span{}, err
	}
	span.StartedAt = parsedStart
	return span, nil
}

func nullableText(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func nullableJSON(value json.RawMessage) any {
	if len(value) == 0 {
		return nil
	}
	return []byte(value)
}

func formatOptionalTime(value *time.Time) any {
	if value == nil || value.IsZero() {
		return nil
	}
	return value.UTC().Format(timeLayout)
}

func parseTime(value string) (time.Time, error) {
	return time.Parse(timeLayout, value)
}

func parseOptionalTime(value sql.NullString) (*time.Time, error) {
	if !value.Valid || value.String == "" {
		return nil, nil
	}
	parsed, err := parseTime(value.String)
	if err != nil {
		return nil, err
	}
	return &parsed, nil
}
