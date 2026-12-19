package cli

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/RohanM-12/AgentCheck/internal/store"
)

const (
	defaultDatabasePath = ".tracecheck/tracecheck.db"
	databaseEnvVariable = "TRACECHECK_DB"
)

type application struct {
	databasePath string
}

// Execute runs the tracecheck command line.
func Execute() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return NewRootCommand().ExecuteContext(ctx)
}

// NewRootCommand builds the command tree with every phase one subcommand attached.
func NewRootCommand() *cobra.Command {
	app := &application{databasePath: databasePathFromEnv()}

	root := &cobra.Command{
		Use:           "tracecheck",
		Short:         "Record, inspect and replay agent traces",
		Long:          "tracecheck records agent runs as trees of spans, stores them locally and prints them for inspection.",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().StringVar(&app.databasePath, "db", app.databasePath, "path to the trace database")

	root.AddCommand(
		newVersionCommand(),
		newIngestCommand(app),
		newListCommand(app),
		newShowCommand(app),
		newReplayCommand(app),
		newEvalCommand(app),
		newCompareCommand(app),
		newViewCommand(app),
		newBenchmarkCommand(app),
	)
	return root
}

func (a *application) openStore() (*store.Repository, error) {
	return store.Open(a.databasePath)
}

func databasePathFromEnv() string {
	if path := os.Getenv(databaseEnvVariable); path != "" {
		return path
	}
	return defaultDatabasePath
}
