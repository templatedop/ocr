// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package scan

import (
	"context"
	"fmt"
	"maps"
	"runtime/debug"
	"sync"
	"time"

	"github.com/alibaba/open-code-review/internal/model"
	"github.com/alibaba/open-code-review/internal/stdout"
	"github.com/alibaba/open-code-review/internal/telemetry"
)

// Coverage reports what happened to every file selected for the scan.
// Selected = Completed + Reused + Failed + NotRun.
type Coverage struct {
	Selected  int64 `json:"selected"`
	Completed int64 `json:"completed"`
	// Reused files carry findings over from the resumed session.
	Reused int64 `json:"reused,omitempty"`
	Failed int64 `json:"failed"`
	// NotRun files were never started, because the token budget or a
	// cancellation stopped the run first.
	NotRun int64 `json:"not_run"`
	// Recovered files failed once and completed in the second pass. They are
	// already part of Completed.
	Recovered   int64        `json:"recovered,omitempty"`
	FailedFiles []FailedFile `json:"failed_files,omitempty"`
	// Excluded counts the files left out before the scan, by reason.
	Excluded map[string]int64 `json:"excluded,omitempty"`
}

// FailedFile names a selected file that has no complete review, and why.
type FailedFile struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Complete reports whether every selected file has a finished review.
func (c Coverage) Complete() bool { return c.Failed == 0 && c.NotRun == 0 }

// Coverage returns the per-file outcome of the last dispatch.
func (a *Agent) Coverage() Coverage {
	a.coverageMu.Lock()
	defer a.coverageMu.Unlock()
	c := a.coverage
	c.Selected = int64(len(a.items))
	c.NotRun = c.Selected - c.Completed - c.Reused - c.Failed
	c.Excluded = maps.Clone(a.excluded)
	c.FailedFiles = append([]FailedFile(nil), c.FailedFiles...)
	return c
}

// fileOutcome is the result of one attempt at one file. An empty reason means
// the file completed.
type fileOutcome struct {
	reason string
	// retryable is false where a second attempt would meet the same limit.
	retryable bool
}

type scanJob struct {
	batch *scanBatch
	item  model.ScanItem
	// firstFailure is why the first attempt failed, while a second is due.
	firstFailure string
	settled      bool
}

// scanBatch is a dedup and checkpoint unit. It does not limit scheduling: files
// of later batches start while this one still has files in flight.
type scanBatch struct {
	index       int
	paths       map[string]bool
	open        int // files without a final outcome
	started     bool
	checkpoints []batchCheckpoint
}

type dispatcher struct {
	agent *Agent
	mu    sync.Mutex
	retry []*scanJob
}

func newBatchJobs(batches [][]model.ScanItem) ([]*scanBatch, []*scanJob) {
	units := make([]*scanBatch, 0, len(batches))
	var jobs []*scanJob
	for i, items := range batches {
		b := &scanBatch{index: i, open: len(items), paths: make(map[string]bool, len(items))}
		for _, it := range items {
			b.paths[it.Path] = true
			jobs = append(jobs, &scanJob{batch: b, item: it})
		}
		units = append(units, b)
	}
	return units, jobs
}

// run works through jobs with at most workers in flight and returns once all
// started files are done. stopped is true when the token budget ended the pass.
//
// The budget gate runs per file before a slot is taken: tokens already spent
// plus an estimate for this file must fit. That bounds the overrun to about one
// file per worker.
func (d *dispatcher) run(ctx context.Context, jobs []*scanJob, workers int, lastAttempt bool) (stopped bool, err error) {
	a := d.agent
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	defer wg.Wait()

	for _, job := range jobs {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if !lastAttempt && d.reuse(ctx, job) {
			continue
		}
		if a.overBudget(job) {
			return true, nil
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return false, ctx.Err()
		}
		wg.Go(func() {
			defer func() { <-sem }()
			var outcome fileOutcome
			if lastAttempt {
				outcome = a.retryFile(ctx, job)
			} else {
				outcome = a.attemptFile(ctx, job)
			}
			if outcome.reason != "" && outcome.retryable && !lastAttempt && ctx.Err() == nil {
				fmt.Fprintf(stdout.Writer(), "[ocr] %s did not finish (%s); trying it again after the other files\n", job.item.Path, outcome.reason)
				job.firstFailure = outcome.reason
				d.mu.Lock()
				d.retry = append(d.retry, job)
				d.mu.Unlock()
				return
			}
			d.finish(ctx, job, outcome, lastAttempt)
		})
	}
	return false, nil
}

func (a *Agent) overBudget(job *scanJob) bool {
	if a.args.MaxTokensBudget <= 0 {
		return false
	}
	used := a.runner.TotalTokensUsed()
	projected := used + estimateFileTokens(job.item, a.planEnabledFor)
	if projected <= a.args.MaxTokensBudget {
		return false
	}
	fmt.Fprintf(stdout.Writer(), "[ocr] token budget reached (used %s + next-file est ≈ %s > budget %s) — skipping %s and remaining files\n",
		humanTokens(used), humanTokens(projected), humanTokens(a.args.MaxTokensBudget), job.item.Path)
	a.recordWarning("token_budget_reached", job.item.Path,
		fmt.Sprintf("stopped in batch #%d: used %d tokens + next-file estimate exceeds budget %d", job.batch.index, used, a.args.MaxTokensBudget))
	a.budgetExceeded.Store(true)
	return true
}

// reuse carries a file's findings over from the resumed session.
func (d *dispatcher) reuse(ctx context.Context, job *scanJob) bool {
	a := d.agent
	item, ok := a.resumeItem(a.scanItemFingerprint(job.item))
	if !ok {
		return false
	}
	for _, cm := range item.Comments {
		a.args.CommentCollector.Add(cm)
	}
	a.coverageMu.Lock()
	a.coverage.Reused++
	a.coverageMu.Unlock()
	d.close(ctx, job.batch, &batchCheckpoint{item: job.item, reused: true, originalComments: item.Comments})
	return true
}

// attemptFile runs one file under its own deadline and contains a panic to it.
func (a *Agent) attemptFile(ctx context.Context, job *scanJob) (outcome fileOutcome) {
	it := job.item
	defer func() {
		if r := recover(); r != nil {
			outcome = fileOutcome{reason: fmt.Sprintf("panic: %v", r), retryable: true}
			fmt.Fprintf(stdout.Writer(), "[ocr] Scan subtask panic for %s: %v\n%s\n", it.Path, r, debug.Stack())
		}
	}()

	if timeout := time.Duration(a.args.ConcurrentTaskTimeout) * time.Minute; timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	completed, stop, err := a.executeSubtask(ctx, it)
	if err != nil {
		fmt.Fprintf(stdout.Writer(), "[ocr] Scan subtask error for %s (batch #%d): %v\n", it.Path, job.batch.index, err)
		telemetry.ErrorEvent(ctx, "scan.subtask.error", err,
			telemetry.AnyToAttr("file.path", it.Path),
			telemetry.AnyToAttr("batch.index", job.batch.index))
		return fileOutcome{reason: err.Error(), retryable: true}
	}
	if !completed {
		return stop
	}
	return fileOutcome{}
}

// retryFile repeats a file that failed in the first pass. Findings from the
// first attempt are put aside so that the repeat cannot double them, and
// restored when the repeat brings none and fails too.
func (a *Agent) retryFile(ctx context.Context, job *scanJob) fileOutcome {
	paths := map[string]bool{job.item.Path: true}
	earlier := a.args.CommentCollector.CommentsForPaths(paths)
	a.args.CommentCollector.ReplaceForPaths(paths, len(earlier), nil)
	a.runner.ForgetDroppedFinding(job.item.Path)

	outcome := a.attemptFile(ctx, job)
	if outcome.reason != "" && len(a.args.CommentCollector.CommentsForPath(job.item.Path)) == 0 {
		for _, cm := range earlier {
			a.args.CommentCollector.Add(cm)
		}
	}
	return outcome
}

// finish records the final outcome of a file.
func (d *dispatcher) finish(ctx context.Context, job *scanJob, outcome fileOutcome, secondAttempt bool) {
	a := d.agent
	it := job.item
	job.settled = true
	if outcome.reason == "" {
		a.coverageMu.Lock()
		a.coverage.Completed++
		if secondAttempt {
			a.coverage.Recovered++
		}
		a.coverageMu.Unlock()
		// Written before dedup so that a killed run loses only files in flight.
		a.session.RecordReviewItemDone(it.Path, it.Path, it.Path, a.scanItemFingerprint(it),
			a.args.CommentCollector.CommentsForPath(it.Path))
		d.close(ctx, job.batch, &batchCheckpoint{item: it})
		return
	}
	a.coverageMu.Lock()
	a.coverage.Failed++
	a.coverage.FailedFiles = append(a.coverage.FailedFiles, FailedFile{Path: it.Path, Reason: outcome.reason})
	a.coverageMu.Unlock()
	a.session.RecordReviewItemFailed(it.Path, it.Path, it.Path, a.scanItemFingerprint(it), outcome.reason)
	a.recordWarning("scan_subtask_error", it.Path, outcome.reason)
	d.close(ctx, job.batch, nil)
}

// close settles one file of b. The last one triggers dedup for the batch, on
// the worker slot of that file so the request still counts towards the limit.
func (d *dispatcher) close(ctx context.Context, b *scanBatch, checkpoint *batchCheckpoint) {
	d.mu.Lock()
	b.started = true
	b.open--
	if checkpoint != nil {
		b.checkpoints = append(b.checkpoints, *checkpoint)
	}
	last := b.open == 0
	d.mu.Unlock()
	if last {
		d.settle(ctx, b)
	}
}

// settle merges duplicate findings of b and writes its final checkpoints.
func (d *dispatcher) settle(ctx context.Context, b *scanBatch) {
	var merged map[string][]model.LlmComment
	if ctx.Err() == nil {
		merged = d.agent.maybeRunDedup(ctx, b.index, b.paths)
	}
	d.agent.recordBatchCheckpoints(b.checkpoints, merged)
}
