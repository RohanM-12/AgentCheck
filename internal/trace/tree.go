package trace

import (
	"fmt"
	"strings"
	"time"
)

type treeNode struct {
	span     Span
	children []*treeNode
}

// RenderTree draws the trace as an indented tree, which is what the show command prints.
func RenderTree(t *Trace) string {
	var out strings.Builder
	fmt.Fprintf(&out, "%s  %s\n", t.Name, t.ID)
	fmt.Fprintf(&out, "  %s\n", TraceSummary(t))

	index := make(map[string]*treeNode, len(t.Spans))
	order := make([]*treeNode, 0, len(t.Spans))
	for _, span := range t.Spans {
		node := &treeNode{span: span}
		index[span.ID] = node
		order = append(order, node)
	}

	roots := make([]*treeNode, 0, 1)
	for _, node := range order {
		if node.span.ParentID == "" {
			roots = append(roots, node)
			continue
		}
		if parent, ok := index[node.span.ParentID]; ok {
			parent.children = append(parent.children, node)
		}
	}

	for i, root := range roots {
		renderNode(&out, root, "", i == len(roots)-1)
	}
	return out.String()
}

// TraceSummary condenses span count, tokens, duration and failures into one line.
func TraceSummary(t *Trace) string {
	usage := t.Usage()
	parts := []string{
		plural(len(t.Spans), "span", "spans"),
		fmt.Sprintf("%d tok", usage.Total()),
		FormatDuration(t.Duration()),
	}
	if failed := len(t.FailedSpans()); failed > 0 {
		parts = append(parts, plural(failed, "failure", "failures"))
	}
	return strings.Join(parts, " · ")
}

// FormatDuration renders a duration as milliseconds below one second and as
// seconds with two decimals above it.
func FormatDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.2fs", d.Seconds())
}

func renderNode(out *strings.Builder, node *treeNode, prefix string, last bool) {
	connector := "├─ "
	if last {
		connector = "└─ "
	}
	out.WriteString(prefix)
	out.WriteString(connector)
	out.WriteString(spanLine(node.span))
	out.WriteString("\n")

	childPrefix := prefix + "│  "
	if last {
		childPrefix = prefix + "   "
	}
	for i, child := range node.children {
		renderNode(out, child, childPrefix, i == len(node.children)-1)
	}
}

func spanLine(span Span) string {
	details := []string{}
	if span.TokensIn > 0 || span.TokensOut > 0 {
		details = append(details, fmt.Sprintf("%d/%d tok", span.TokensIn, span.TokensOut))
	}
	if span.LatencyMS > 0 {
		details = append(details, FormatDuration(time.Duration(span.LatencyMS)*time.Millisecond))
	}
	line := fmt.Sprintf("%s %s", span.Kind, span.Name)
	if len(details) > 0 {
		line += "  ·  " + strings.Join(details, " · ")
	}
	if span.Error != "" {
		line += "  !! " + span.Error
	}
	return line
}

func plural(count int, singular, multiple string) string {
	if count == 1 {
		return fmt.Sprintf("%d %s", count, singular)
	}
	return fmt.Sprintf("%d %s", count, multiple)
}
