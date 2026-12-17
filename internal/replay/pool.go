package replay

import (
	"context"
	"sync"

	"github.com/RohanM-12/AgentCheck/internal/trace"
)

// Outcome is the result of replaying one trace in a pooled batch.
type Outcome struct {
	Result Result
	Err    error
}

// Many replays traces concurrently with at most concurrency workers. Outcomes
// keep the input order, and one failing trace never cancels the others.
func Many(ctx context.Context, recorded []*trace.Trace, options Options, concurrency int) []Outcome {
	outcomes := make([]Outcome, len(recorded))
	if len(recorded) == 0 {
		return outcomes
	}
	if concurrency < 1 {
		concurrency = 1
	}
	if concurrency > len(recorded) {
		concurrency = len(recorded)
	}

	jobs := make(chan int)
	var workers sync.WaitGroup
	for worker := 0; worker < concurrency; worker++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for index := range jobs {
				result, err := Trace(ctx, recorded[index], options)
				outcomes[index] = Outcome{Result: result, Err: err}
			}
		}()
	}

dispatch:
	for index := range recorded {
		select {
		case jobs <- index:
		case <-ctx.Done():
			for remaining := index; remaining < len(recorded); remaining++ {
				outcomes[remaining] = Outcome{Err: ctx.Err()}
			}
			break dispatch
		}
	}
	close(jobs)
	workers.Wait()
	return outcomes
}
