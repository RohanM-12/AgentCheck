package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/RohanM-12/AgentCheck/internal/trace"
)

type showOptions struct {
	json bool
}

func newShowCommand(app *application) *cobra.Command {
	options := &showOptions{}

	command := &cobra.Command{
		Use:   "show <trace>",
		Short: "Print one trace as an indented tree",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runShow(cmd.Context(), cmd.OutOrStdout(), app, options, args[0])
		},
	}

	command.Flags().BoolVar(&options.json, "json", false, "print the stored trace as json")
	return command
}

func runShow(ctx context.Context, out io.Writer, app *application, options *showOptions, reference string) error {
	repository, err := app.openStore()
	if err != nil {
		return err
	}
	defer repository.Close()

	id, err := repository.ResolveID(ctx, reference)
	if err != nil {
		return err
	}
	recorded, err := repository.GetTrace(ctx, id)
	if err != nil {
		return err
	}

	if options.json {
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(recorded)
	}
	fmt.Fprint(out, trace.RenderTree(recorded))
	return nil
}
