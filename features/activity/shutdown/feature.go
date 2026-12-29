package shutdown

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"go.temporal.io/sdk/activity"

	"github.com/temporalio/features/harness/go/harness"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

var Feature = harness.Feature{
	Workflows:  Workflow,
	Activities: activities,
	WorkerOptions: worker.Options{
		WorkerStopTimeout: 1 * time.Second,
	},
	Execute:         Execute,
	ExpectRunResult: "done",
}

func Execute(ctx context.Context, r *harness.Runner) (client.WorkflowRun, error) {
	run, err := r.ExecuteDefault(ctx)
	if err != nil {
		return nil, err
	}

	// Stop the worker only after it is running all three activities.
	// Otherwise the restarted worker can pick them up and they wait out their timeout.
	timeout := time.After(10 * time.Second)
	for _, started := range []*startedSignal{cancelSuccessStarted, cancelFailureStarted, cancelIgnoreStarted} {
		select {
		case <-started.ch:
		case <-timeout:
			return nil, fmt.Errorf("activities did not all start on the original worker")
		}
	}

	r.StopWorker()
	err = r.StartWorker()
	if err != nil {
		return nil, err
	}

	return run, nil
}

func Workflow(ctx workflow.Context) (string, error) {
	gracefulCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		ScheduleToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: 1,
		},
	})
	ignoreCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		// Long enough for a slow pickup, shorter than CancelIgnore's 15s sleep.
		ScheduleToCloseTimeout: 10 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: 1,
		},
	})

	fut := workflow.ExecuteActivity(gracefulCtx, activities.CancelSuccess)
	fut1 := workflow.ExecuteActivity(gracefulCtx, activities.CancelFailure)
	fut2 := workflow.ExecuteActivity(ignoreCtx, activities.CancelIgnore)

	err := fut.Get(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("expected activity to succeed, got %v", err)
	}

	err = fut1.Get(ctx, nil)
	if err == nil || !strings.Contains(err.Error(), "worker is shutting down") {
		return "", fmt.Errorf("expected activity to fail with 'worker is shutting down', got %v", err)
	}

	err = fut2.Get(ctx, nil)
	if !strings.Contains(err.Error(), "(type: ScheduleToClose)") {
		return "", fmt.Errorf("expected activity to fail with ScheduleToClose timeout, got %v", err)
	}

	return "done", nil
}

var activities = &Activities{}

var (
	cancelSuccessStarted = newStartedSignal()
	cancelFailureStarted = newStartedSignal()
	cancelIgnoreStarted  = newStartedSignal()
)

// startedSignal closes ch the first time an activity starts.
type startedSignal struct {
	once sync.Once
	ch   chan struct{}
}

func newStartedSignal() *startedSignal {
	return &startedSignal{ch: make(chan struct{})}
}

func (s *startedSignal) mark() {
	s.once.Do(func() { close(s.ch) })
}

type Activities struct{}

func (a *Activities) CancelSuccess(ctx context.Context) error {
	cancelSuccessStarted.mark()
	<-activity.GetWorkerStopChannel(ctx)
	return nil
}

func (a *Activities) CancelFailure(ctx context.Context) error {
	cancelFailureStarted.mark()
	<-activity.GetWorkerStopChannel(ctx)
	return fmt.Errorf("worker is shutting down")
}

func (a *Activities) CancelIgnore(ctx context.Context) error {
	cancelIgnoreStarted.mark()
	time.Sleep(15 * time.Second)
	return nil
}
