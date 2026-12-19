package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/RohanM-12/AgentCheck/internal/benchmark"
	"github.com/RohanM-12/AgentCheck/internal/store"
	"github.com/RohanM-12/AgentCheck/internal/trace"
)

type benchmarkExportOptions struct {
	configPath string
	variant    string
	modelName  string
	outputPath string
}

type benchmarkImportOptions struct {
	resultsPath     string
	predictionsPath string
	configPath      string
	variant         string
	modelName       string
	suite           string
	tag             string
}

func newBenchmarkCommand(app *application) *cobra.Command {
	command := &cobra.Command{
		Use:   "benchmark",
		Short: "Export SWE-bench predictions and import official harness results",
		Long: "Turn recorded agent traces into SWE-bench predictions JSONL for the official harness, " +
			"then import harness results back into tracecheck runs linked to those traces.",
	}
	command.AddCommand(newBenchmarkExportCommand(app), newBenchmarkImportCommand(app))
	return command
}

func newBenchmarkExportCommand(app *application) *cobra.Command {
	options := &benchmarkExportOptions{}
	command := &cobra.Command{
		Use:   "export",
		Short: "Export SWE-bench predictions JSONL from recorded traces",
		Long: "Read traces carrying SWE-bench metadata (instance_id and model_patch or a patch span output) " +
			"and write predictions JSONL in the format expected by the official SWE-bench harness.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runBenchmarkExport(cmd.Context(), cmd.OutOrStdout(), app, options)
		},
	}
	flags := command.Flags()
	flags.StringVar(&options.configPath, "config", "", "benchmark YAML config with instances and variants")
	flags.StringVar(&options.variant, "variant", "", "agent variant from the config or trace metadata")
	flags.StringVar(&options.modelName, "model-name", "", "model_name_or_path label written to predictions")
	flags.StringVar(&options.outputPath, "out", "", "output predictions JSONL path (required)")
	return command
}

func newBenchmarkImportCommand(app *application) *cobra.Command {
	options := &benchmarkImportOptions{}
	command := &cobra.Command{
		Use:   "import",
		Short: "Import SWE-bench harness results as a tracecheck eval run",
		Long: "Parse official SWE-bench harness results (results JSON/JSONL or a directory of report.json files), " +
			"link each instance to its recorded agent trace and store a comparable eval run.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runBenchmarkImport(cmd.Context(), cmd.OutOrStdout(), app, options)
		},
	}
	flags := command.Flags()
	flags.StringVar(&options.resultsPath, "results", "", "harness results JSON/JSONL file or log directory (required)")
	flags.StringVar(&options.predictionsPath, "predictions", "", "predictions JSONL used for model name and expected instances")
	flags.StringVar(&options.configPath, "config", "", "benchmark YAML config with instances and variants")
	flags.StringVar(&options.variant, "variant", "", "agent variant from the config")
	flags.StringVar(&options.modelName, "model-name", "", "override model_name_or_path for the imported run")
	flags.StringVar(&options.suite, "suite", "", "suite name for the imported run (defaults to the config name or swe-bench)")
	flags.StringVar(&options.tag, "tag", "", "tag the imported run for baseline selection")
	return command
}

func runBenchmarkExport(ctx context.Context, out io.Writer, app *application, options *benchmarkExportOptions) error {
	if options == nil {
		return errors.New("benchmark export: options are required")
	}
	if strings.TrimSpace(options.outputPath) == "" {
		return errors.New("benchmark export needs --out")
	}
	config, _, err := loadBenchmarkConfig(options.configPath)
	if err != nil {
		return err
	}
	variantName := strings.TrimSpace(options.variant)
	var variant *benchmark.Variant
	if config != nil {
		if variantName != "" {
			found, ok := config.Variant(variantName)
			if !ok {
				return fmt.Errorf("unknown benchmark variant %q", variantName)
			}
			variant = found
		} else if strings.TrimSpace(options.modelName) == "" && len(config.Variants) == 1 {
			variant = &config.Variants[0]
			variantName = variant.Name
		} else if strings.TrimSpace(options.modelName) == "" {
			return fmt.Errorf("benchmark config has %d variants: pass --variant", len(config.Variants))
		}
	}
	modelName := firstNonEmpty(strings.TrimSpace(options.modelName), variantName)
	if modelName == "" {
		return errors.New("benchmark export needs --model-name or --variant (or a single-variant --config)")
	}
	filterVariant := variantName
	if filterVariant == "" && variant != nil {
		filterVariant = variant.Name
	}
	var instances []string
	if config != nil {
		instances = config.Instances
	}

	repository, err := app.openStore()
	if err != nil {
		return err
	}
	defer repository.Close()
	traces, err := loadBenchmarkTraces(ctx, repository, nil)
	if err != nil {
		return err
	}
	predictions, summary, err := benchmark.ExportPredictions(traces, benchmark.ExportOptions{
		ModelNameOrPath: modelName,
		Variant:         filterVariant,
		Instances:       instances,
	})
	if err != nil {
		return err
	}
	var buffer bytes.Buffer
	if err := benchmark.WritePredictions(&buffer, predictions); err != nil {
		return err
	}
	if dir := filepath.Dir(options.outputPath); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create predictions directory: %w", err)
		}
	}
	if err := os.WriteFile(options.outputPath, buffer.Bytes(), 0o644); err != nil {
		return fmt.Errorf("write predictions %s: %w", options.outputPath, err)
	}
	if _, err := fmt.Fprintf(out, "exported %d predictions to %s · model %s · empty patches %d\n",
		summary.Predictions, options.outputPath, modelName, summary.EmptyPatch); err != nil {
		return err
	}
	if len(summary.Missing) > 0 {
		if _, err := fmt.Fprintf(out, "missing %d configured instances: %s\n",
			len(summary.Missing), strings.Join(summary.Missing, ", ")); err != nil {
			return err
		}
	}
	return nil
}

func runBenchmarkImport(ctx context.Context, out io.Writer, app *application, options *benchmarkImportOptions) error {
	if options == nil {
		return errors.New("benchmark import: options are required")
	}
	if strings.TrimSpace(options.resultsPath) == "" {
		return errors.New("benchmark import needs --results")
	}
	config, configData, err := loadBenchmarkConfig(options.configPath)
	if err != nil {
		return err
	}
	predictions, err := readBenchmarkPredictions(options.predictionsPath)
	if err != nil {
		return err
	}

	variantName := strings.TrimSpace(options.variant)
	var variant *benchmark.Variant
	if config != nil && variantName != "" {
		found, ok := config.Variant(variantName)
		if !ok {
			return fmt.Errorf("unknown benchmark variant %q", variantName)
		}
		variant = found
	}
	modelName := strings.TrimSpace(options.modelName)
	if modelName == "" && variant != nil {
		modelName = variant.Name
	}
	if modelName == "" && len(predictions) > 0 {
		predictionModel, err := predictionModelName(predictions)
		if err != nil {
			return err
		}
		if predictionModel != "" {
			modelName = predictionModel
			if config != nil && variant == nil {
				if found, ok := config.Variant(predictionModel); ok {
					variant = found
				}
			}
		}
	}
	if config != nil && variant == nil && variantName == "" && modelName == "" {
		if len(config.Variants) == 1 {
			variant = &config.Variants[0]
			modelName = variant.Name
		} else {
			return fmt.Errorf("benchmark config has %d variants: pass --variant", len(config.Variants))
		}
	}
	if variantName != "" && modelName == "" {
		modelName = variantName
	}
	if modelName == "" {
		return errors.New("benchmark import needs --model-name, --variant or --predictions")
	}

	results, err := benchmark.CollectResults(options.resultsPath)
	if err != nil {
		return err
	}
	expected := make([]string, 0)
	if config != nil {
		expected = append(expected, config.Instances...)
	}
	for _, prediction := range predictions {
		expected = append(expected, prediction.InstanceID)
	}
	if len(predictions) == 0 && config == nil {
		expected = nil
	}

	repository, err := app.openStore()
	if err != nil {
		return err
	}
	defer repository.Close()
	needed := make(map[string]struct{}, len(expected)+len(results))
	for _, id := range expected {
		needed[id] = struct{}{}
	}
	for _, result := range results {
		needed[result.InstanceID] = struct{}{}
	}
	traces, err := loadBenchmarkTraces(ctx, repository, needed)
	if err != nil {
		return err
	}

	suite := firstNonEmpty(strings.TrimSpace(options.suite), configName(config), "swe-bench")
	now := time.Now().UTC()
	run, err := benchmark.BuildRun(results, benchmark.ImportOptions{
		Suite:             suite,
		ModelNameOrPath:   modelName,
		Tag:               strings.TrimSpace(options.tag),
		SuiteYAML:         configData,
		StartedAt:         now,
		EndedAt:           now,
		ExpectedInstances: expected,
		Traces:            traces,
	})
	if err != nil {
		return err
	}
	if err := repository.SaveEvalRun(ctx, run); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(out, benchmark.FormatImportSummary(run)); err != nil {
		return err
	}
	suffix := ""
	if run.Tag != "" {
		suffix = " · tag " + run.Tag
	}
	_, err = fmt.Fprintf(out, "suite %s · model %s%s\n", run.Suite, run.Model, suffix)
	return err
}

func loadBenchmarkConfig(path string) (*benchmark.Config, string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, "", nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("read benchmark config %s: %w", path, err)
	}
	config, err := benchmark.LoadConfig(data)
	if err != nil {
		return nil, "", fmt.Errorf("load benchmark config %s: %w", path, err)
	}
	return config, string(data), nil
}

func readBenchmarkPredictions(path string) ([]benchmark.Prediction, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read predictions %s: %w", path, err)
	}
	defer file.Close()
	predictions, err := benchmark.ReadPredictions(file)
	if err != nil {
		return nil, fmt.Errorf("load predictions %s: %w", path, err)
	}
	return predictions, nil
}

func predictionModelName(predictions []benchmark.Prediction) (string, error) {
	names := make(map[string]struct{})
	selected := ""
	for _, prediction := range predictions {
		name := strings.TrimSpace(prediction.ModelNameOrPath)
		if name == "" {
			continue
		}
		names[name] = struct{}{}
		if selected == "" {
			selected = name
		}
	}
	if len(names) > 1 {
		return "", errors.New("predictions contain multiple model_name_or_path values: pass --model-name or --variant")
	}
	return selected, nil
}

func loadBenchmarkTraces(ctx context.Context, repository *store.Repository, needed map[string]struct{}) ([]*trace.Trace, error) {
	summaries, err := repository.ListAllTraces(ctx)
	if err != nil {
		return nil, err
	}
	traces := make([]*trace.Trace, 0, len(summaries))
	for _, summary := range summaries {
		probe := &trace.Trace{ID: summary.ID, Metadata: summary.Metadata, Model: summary.Model}
		instanceID := benchmark.TraceInstanceID(probe)
		if instanceID == "" {
			continue
		}
		if needed != nil {
			if _, ok := needed[instanceID]; !ok {
				continue
			}
		}
		loaded, err := repository.GetTrace(ctx, summary.ID)
		if err != nil {
			return nil, err
		}
		traces = append(traces, loaded)
	}
	return traces, nil
}

func configName(config *benchmark.Config) string {
	if config == nil {
		return ""
	}
	return config.Name
}
