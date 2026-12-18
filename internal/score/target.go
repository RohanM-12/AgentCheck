package score

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/RohanM-12/AgentCheck/internal/provider"
	"github.com/RohanM-12/AgentCheck/internal/trace"
)

type targetKind int

const (
	targetOutput targetKind = iota
	targetTrace
	targetTool
	targetSpan
)

type target struct {
	kind targetKind
	name string
	spec string
}

func parseTarget(spec string) (target, error) {
	trimmed := strings.TrimSpace(spec)
	switch {
	case trimmed == "" || trimmed == "output":
		return target{kind: targetOutput, spec: "output"}, nil
	case trimmed == "trace":
		return target{kind: targetTrace, spec: "trace"}, nil
	case strings.HasPrefix(trimmed, "tool:"):
		name := strings.TrimSpace(strings.TrimPrefix(trimmed, "tool:"))
		if name == "" {
			return target{}, fmt.Errorf("target %q is missing a tool name", trimmed)
		}
		return target{kind: targetTool, name: name, spec: trimmed}, nil
	case strings.HasPrefix(trimmed, "span:"):
		id := strings.TrimSpace(strings.TrimPrefix(trimmed, "span:"))
		if id == "" {
			return target{}, fmt.Errorf("target %q is missing a span id", trimmed)
		}
		return target{kind: targetSpan, name: id, spec: trimmed}, nil
	default:
		return target{}, fmt.Errorf("unknown target %q: use output, trace, tool:<name> or span:<id>", trimmed)
	}
}

func (t target) String() string {
	return t.spec
}

func (t target) resolve(recorded *trace.Trace) (string, bool) {
	switch t.kind {
	case targetOutput:
		span, ok := lastLLMSpan(recorded)
		if !ok {
			return "", false
		}
		return spanOutputText(span.Output), true
	case targetTrace:
		var out strings.Builder
		for _, span := range recorded.Spans {
			out.WriteString(string(span.Kind))
			out.WriteString(" ")
			out.WriteString(span.Name)
			out.WriteString("\n")
			out.WriteString(spanOutputText(span.Output))
			out.WriteString("\n")
		}
		return out.String(), true
	case targetTool:
		for index := len(recorded.Spans) - 1; index >= 0; index-- {
			span := recorded.Spans[index]
			if span.Kind == trace.KindTool && span.Name == t.name {
				return spanOutputText(span.Output), true
			}
		}
		return "", false
	case targetSpan:
		for _, span := range recorded.Spans {
			if span.ID == t.name {
				return spanOutputText(span.Output), true
			}
		}
		return "", false
	default:
		return "", false
	}
}

func lastLLMSpan(recorded *trace.Trace) (trace.Span, bool) {
	for index := len(recorded.Spans) - 1; index >= 0; index-- {
		if recorded.Spans[index].Kind == trace.KindLLM {
			return recorded.Spans[index], true
		}
	}
	return trace.Span{}, false
}

func spanOutputText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text
	}
	var response provider.Response
	if err := json.Unmarshal(raw, &response); err == nil {
		if response.Text != "" || response.TokensIn > 0 || response.TokensOut > 0 || len(response.ToolCalls) > 0 {
			return response.Text
		}
	}
	return string(raw)
}

func toolNames(recorded *trace.Trace) []string {
	names := make([]string, 0)
	for _, span := range recorded.Spans {
		if span.Kind == trace.KindTool {
			names = append(names, span.Name)
		}
	}
	return names
}

func actionSteps(recorded *trace.Trace) int {
	steps := 0
	for _, span := range recorded.Spans {
		if span.Kind == trace.KindLLM || span.Kind == trace.KindTool {
			steps++
		}
	}
	return steps
}
