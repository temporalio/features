package cancel_without_heartbeat

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/temporalio/features/harness/go/harness"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/grpc"
)

const (
	activityStarted  = "activity-started"
	activityCanceled = "activity-canceled"
)

var Feature = harness.Feature{
	Workflows:  Workflow,
	Activities: WaitForCancellation,
	Execute:    execute,
}

func execute(ctx context.Context, runner *harness.Runner) (client.WorkflowRun, error) {
	runner.StopWorker()

	commandPollStarted := make(chan struct{})
	markCommandPollStarted := sync.OnceFunc(func() { close(commandPollStarted) })
	options := runner.Feature.ClientOptions
	options.WorkerHeartbeatInterval = time.Second
	options.ConnectionOptions.DialOptions = []grpc.DialOption{
		grpc.WithChainUnaryInterceptor(func(
			ctx context.Context, method string, req any, reply any, conn *grpc.ClientConn,
			invoke grpc.UnaryInvoker, opts ...grpc.CallOption,
		) error {
			if poll, ok := req.(*workflowservice.PollNexusTaskQueueRequest); ok &&
				poll.GetTaskQueue().GetKind() == enumspb.TASK_QUEUE_KIND_WORKER_COMMANDS {
				markCommandPollStarted()
			}
			return invoke(ctx, method, req, reply, conn, opts...)
		}),
	}
	workerClient, err := client.DialContext(ctx, options)
	if err != nil {
		return nil, err
	}
	runner.Client.Close()
	runner.Client = workerClient

	// Activity polls only advertise the control queue after command polling starts.
	bootstrap := worker.New(workerClient, runner.TaskQueue+"-bootstrap", worker.Options{})
	if err := bootstrap.Start(); err != nil {
		return nil, err
	}
	defer bootstrap.Stop()

	readyCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	select {
	case <-commandPollStarted:
	case <-readyCtx.Done():
		return nil, fmt.Errorf("waiting for worker command poller: %w", readyCtx.Err())
	}
	if err := runner.StartWorker(); err != nil {
		return nil, err
	}
	return runner.ExecuteDefault(ctx)
}

func Workflow(ctx workflow.Context) error {
	actCtx, cancel := workflow.WithCancel(workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout:   30 * time.Second,
		RetryPolicy:           harness.RetryDisabled,
		DisableEagerExecution: true,
		WaitForCancellation:   true,
	}))
	defer cancel()
	result := workflow.ExecuteActivity(actCtx, WaitForCancellation)

	workflow.GetSignalChannel(ctx, activityStarted).Receive(ctx, nil)
	cancel()
	if err := result.Get(ctx, nil); !temporal.IsCanceledError(err) {
		return harness.AppErrorf("expected activity cancellation error, got: %v", err)
	}
	if received, _ := workflow.GetSignalChannel(ctx, activityCanceled).ReceiveWithTimeout(ctx, 5*time.Second, nil); !received {
		return harness.AppErrorf("activity did not acknowledge cancellation")
	}
	return nil
}

func WaitForCancellation(ctx context.Context) error {
	execution := activity.GetInfo(ctx).WorkflowExecution
	client := activity.GetClient(ctx)
	if err := client.SignalWorkflow(ctx, execution.ID, execution.RunID, activityStarted, nil); err != nil {
		return err
	}

	<-ctx.Done()
	if ctx.Err() != context.Canceled {
		return ctx.Err()
	}
	signalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := client.SignalWorkflow(signalCtx, execution.ID, execution.RunID, activityCanceled, nil); err != nil {
		return err
	}
	return ctx.Err()
}
