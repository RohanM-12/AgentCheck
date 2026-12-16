package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/RohanM-12/AgentCheck/internal/trace"
)

type ingestOptions struct {
	name     string
	metadata []string
}

func newIngestCommand(app *application) *cobra.Command {
	options := &ingestOptions{}

	command := &cobra.Command{
		Use:   "ingest [file...]",
		Short: "Load JSONL traces into the database",
		Long:  "Read newline-delimited trace objects from files or standard input and store them.",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runIngest(cmd.Context(), cmd.OutOrStdout(), app, options, args)
		},
	}

	command.Flags().StringVar(&options.name, "name", "", "override the trace name (single trace only)")
	command.Flags().StringArrayVar(&options.metadata, "meta", nil, "attach metadata as key=value (repeatable)")
	return command
}

func runIngest(ctx context.Context, out io.Writer, app *application, options *ingestOptions, sources []string) error {
	metadata, err := parseMetadata(options.metadata)
	if err != nil {
		return err
	}

	repository, err := app.openStore()
	if err != nil {
		return err
	}
	defer repository.Close()

	total := 0
	for _, source := range sources {
		traces, err := readTraces(source, options.name)
		if err != nil {
			return err
		}
		for _, recorded := range traces {
			for key, value := range metadata {
				recorded.Metadata[key] = value
			}
			if err := repository.SaveTrace(ctx, recorded); err != nil {
				return err
			}
			total++
			fmt.Fprintf(out, "stored %s  %s  (%s)\n", recorded.ID, recorded.Name, pluralSpans(len(recorded.Spans)))
		}
	}
	fmt.Fprintf(out, "ingested %d %s\n", total, pluralWord(total, "trace", "traces"))
	return nil
}

func readTraces(source string, nameOverride string) ([]*trace.Trace, error) {
	reader := io.Reader(os.Stdin)
	label := "stdin"
	if source != "-" {
		file, err := os.Open(source)
		if err != nil {
			return nil, fmt.Errorf("open %s: %w", source, err)
		}
		defer file.Close()
		reader = file
		label = source
	}

	traces, err := trace.DecodeJSONL(reader, label)
	if err != nil {
		return nil, err
	}
	if nameOverride == "" {
		return traces, nil
	}
	if len(traces) != 1 {
		return nil, fmt.Errorf("--name requires exactly one trace, %s contains %d", label, len(traces))
	}
	traces[0].Name = nameOverride
	return traces, nil
}

func parseMetadata(pairs []string) (map[string]string, error) {
	metadata := make(map[string]string, len(pairs))
	for _, pair := range pairs {
		key, value, found := strings.Cut(pair, "=")
		key = strings.TrimSpace(key)
		if !found || key == "" {
			return nil, fmt.Errorf("invalid metadata %q: expected key=value", pair)
		}
		metadata[key] = strings.TrimSpace(value)
	}
	return metadata, nil
}

func pluralSpans(count int) string {
	return fmt.Sprintf("%d %s", count, pluralWord(count, "span", "spans"))
}

func pluralWord(count int, singular, multiple string) string {
	if count == 1 {
		return singular
	}
	return multiple
}
