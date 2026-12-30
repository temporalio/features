package heartbeating

import (
	"context"
	"fmt"
	"time"

	"github.com/temporalio/features/harness/go/harness"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"
)

var Feature = harness.Feature{
	Workflows: Workflow,
	ClientOptions: client.Options{
		WorkerHeartbeatInterval: time.Second,
	},
	Execute: execute,
}

func Workflow(workflow.Context) error { return nil }

func execute(ctx context.Context, r *harness.Runner) (client.WorkflowRun, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	service := r.Client.WorkflowService()
	list := &workflowservice.ListWorkersRequest{
		Namespace: r.Namespace,
		Query:     fmt.Sprintf("TaskQueue=%q", r.TaskQueue),
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	var instanceKey string
	var firstHeartbeat time.Time
	for {
		// 1. List workers
		if instanceKey == "" {
			resp, err := service.ListWorkers(ctx, list)
			if err != nil {
				return nil, fmt.Errorf("list workers: %w", err)
			}
			for _, info := range resp.GetWorkersInfo() {
				heartbeat := info.GetWorkerHeartbeat()
				if heartbeat.GetTaskQueue() == r.TaskQueue {
					instanceKey = heartbeat.GetWorkerInstanceKey()
					if instanceKey == "" {
						return nil, fmt.Errorf("listed worker on %q has no instance key", r.TaskQueue)
					}
					break
				}
			}
		}
		// 2. Describe the worker
		if instanceKey != "" {
			resp, err := service.DescribeWorker(ctx, &workflowservice.DescribeWorkerRequest{
				Namespace:         r.Namespace,
				WorkerInstanceKey: instanceKey,
			})
			if err != nil {
				return nil, fmt.Errorf("describe worker %q: %w", instanceKey, err)
			}
			heartbeat := resp.GetWorkerInfo().GetWorkerHeartbeat()
			if heartbeat.GetWorkerInstanceKey() != instanceKey || heartbeat.GetTaskQueue() != r.TaskQueue {
				return nil, fmt.Errorf("described worker does not match instance %q and queue %q", instanceKey, r.TaskQueue)
			}
			if heartbeat.GetHeartbeatTime() == nil {
				return nil, fmt.Errorf("described worker %q has no heartbeat timestamp", instanceKey)
			}
			heartbeatTime := heartbeat.GetHeartbeatTime().AsTime()
			// 3. Recurring heartbeat
			if firstHeartbeat.IsZero() {
				firstHeartbeat = heartbeatTime
			} else if heartbeatTime.After(firstHeartbeat) {
				return nil, nil
			}
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("waiting for recurring worker heartbeat on %q (instance %q): %w", r.TaskQueue, instanceKey, ctx.Err())
		case <-ticker.C:
		}
	}
}
