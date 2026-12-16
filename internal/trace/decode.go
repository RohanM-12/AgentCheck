package trace

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

const maxLineBytes = 8 << 20

// DecodeJSONL reads newline-delimited trace objects. Blank lines are skipped and
// every error names the source and line that produced it.
func DecodeJSONL(r io.Reader, source string) ([]*Trace, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64<<10), maxLineBytes)

	var traces []*Trace
	for line := 1; scanner.Scan(); line++ {
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			continue
		}
		record := make([]byte, len(raw))
		copy(record, raw)

		var parsed Trace
		if err := json.Unmarshal(record, &parsed); err != nil {
			return nil, fmt.Errorf("%s:%d: invalid trace json: %w", source, line, err)
		}
		if err := parsed.Normalize(record); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", source, line, err)
		}
		traces = append(traces, &parsed)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("%s: read traces: %w", source, err)
	}
	if len(traces) == 0 {
		return nil, fmt.Errorf("%s: no traces found", source)
	}
	return traces, nil
}
