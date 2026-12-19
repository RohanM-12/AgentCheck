package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"time"

	"github.com/spf13/cobra"

	"github.com/RohanM-12/AgentCheck/internal/server"
)

type viewOptions struct {
	addr   string
	noOpen bool
}

func newViewCommand(app *application) *cobra.Command {
	options := &viewOptions{}
	command := &cobra.Command{
		Use:   "view",
		Short: "Serve the local web viewer for eval runs and traces",
		Long: "Start a local HTTP server that serves the embedded tracecheck viewer UI and its JSON API, " +
			"reading eval runs and traces from the local database. Opens the viewer in your browser.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runView(cmd.Context(), cmd.OutOrStdout(), app, options)
		},
	}
	flags := command.Flags()
	flags.StringVar(&options.addr, "addr", "127.0.0.1:0", "address for the viewer server (host:port, port 0 picks a free port)")
	flags.BoolVar(&options.noOpen, "no-open", false, "print the viewer URL without opening a browser")
	return command
}

func runView(ctx context.Context, out io.Writer, app *application, options *viewOptions) error {
	if options == nil {
		return errors.New("view: options are required")
	}
	repository, err := app.openStore()
	if err != nil {
		return err
	}
	defer repository.Close()

	listener, err := net.Listen("tcp", options.addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", options.addr, err)
	}
	url := viewerURL(listener.Addr())
	if _, err := fmt.Fprintf(out, "viewer listening at %s\n", url); err != nil {
		listener.Close()
		return err
	}
	if !options.noOpen {
		if err := openBrowser(url); err != nil {
			fmt.Fprintf(out, "could not open browser automatically: %v\n", err)
		}
	}

	httpServer := &http.Server{
		Handler:           server.New(repository),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- httpServer.Serve(listener)
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shut down viewer: %w", err)
		}
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func viewerURL(addr net.Addr) string {
	host, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		return "http://" + addr.String()
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

func openBrowser(url string) error {
	var command string
	args := []string{url}
	switch runtime.GOOS {
	case "darwin":
		command = "open"
	case "windows":
		command = "rundll32"
		args = []string{"url.dll,FileProtocolHandler", url}
	default:
		command = "xdg-open"
	}
	return exec.Command(command, args...).Start()
}
