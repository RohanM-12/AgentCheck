package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/RohanM-12/AgentCheck/internal/store"
	"github.com/RohanM-12/AgentCheck/internal/trace"
)

type listOptions struct {
	limit int
	json  bool
}

func newListCommand(app *application) *cobra.Command {
	options := &listOptions{}

	command := &cobra.Command{
		Use:   "list",
		Short: "List stored traces",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runList(cmd.Context(), cmd.OutOrStdout(), app, options)
		},
	}

	command.Flags().IntVar(&options.limit, "limit", 50, "maximum number of traces to print")
	command.Flags().BoolVar(&options.json, "json", false, "print summaries as json")
	return command
}

func runList(ctx context.Context, out io.Writer, app *application, options *listOptions) error {
	repository, err := app.openStore()
	if err != nil {
		return err
	}
	defer repository.Close()

	summaries, err := repository.ListTraces(ctx, options.limit)
	if err != nil {
		return err
	}

	if options.json {
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(summaries)
	}
	if len(summaries) == 0 {
		fmt.Fprintln(out, "no traces stored yet")
		return nil
	}

	writer := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(writer, "ID\tSTARTED\tSPANS\tTOKENS\tDURATION\tCOST\tMODEL\tNAME")
	for _, summary := range summaries {
		fmt.Fprintf(writer, "%s\t%s\t%d\t%d\t%s\t%s\t%s\t%s\n",
			summary.ID,
			formatTimestamp(summary.StartedAt),
			summary.Spans,
			summary.TokensIn+summary.TokensOut,
			durationLabel(summary.Duration()),
			summaryCostLabel(summary),
			summaryModelLabel(summary),
			summaryLabel(summary),
		)
	}
	return writer.Flush()
}

func summaryCostLabel(summary store.Summary) string {
	if summary.Model == "" && summary.SourceTraceID == "" {
		return "-"
	}
	if summary.Metadata["priced"] == "false" {
		return "unpriced"
	}
	return trace.FormatCost(summary.CostUSD)
}

func summaryModelLabel(summary store.Summary) string {
	if summary.Model == "" {
		return "-"
	}
	return summary.Model
}

func formatTimestamp(value time.Time) string {
	return value.UTC().Format("2006-01-02 15:04")
}

func durationLabel(duration time.Duration) string {
	if duration <= 0 {
		return "-"
	}
	return trace.FormatDuration(duration)
}

func summaryLabel(summary store.Summary) string {
	if summary.Failures > 0 {
		return fmt.Sprintf("%s (%d failed)", summary.Name, summary.Failures)
	}
	return summary.Name
}
