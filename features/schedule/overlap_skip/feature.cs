namespace schedule.overlap_skip;

using Temporalio.Api.Enums.V1;
using Temporalio.Client;
using Temporalio.Client.Schedules;
using Temporalio.Features.Harness;
using Temporalio.Worker;
using Temporalio.Workflows;

class Feature : IFeature
{
    [Workflow]
    class MyWorkflow
    {
        private bool unblocked;

        [WorkflowRun]
        public Task RunAsync() => Workflow.WaitConditionAsync(() => unblocked);

        [WorkflowSignal("unblock")]
        public Task UnblockAsync()
        {
            unblocked = true;
            return Task.CompletedTask;
        }
    }

    public void ConfigureWorker(Runner runner, TemporalWorkerOptions options) =>
        options.AddWorkflow<MyWorkflow>();

    public async Task<WorkflowHandle?> ExecuteAsync(Runner runner)
    {
        // 1. Create a paused SKIP schedule with a blocking workflow.
        var handle = await runner.Client.CreateScheduleAsync(
            $"schedule-overlap-skip-{Guid.NewGuid()}",
            new Schedule(
                Action: ScheduleActionStartWorkflow.Create(
                    (MyWorkflow wf) => wf.RunAsync(),
                    new(id: $"wf-{Guid.NewGuid()}", taskQueue: runner.WorkerOptions.TaskQueue!)),
                Spec: new() { Intervals = [new(Every: TimeSpan.FromHours(1))] })
            {
                Policy = new() { Overlap = ScheduleOverlapPolicy.Skip },
                State = new() { Paused = true },
            });

        async Task<ScheduleInfo> WaitForAsync(int running, int skipped)
        {
            var deadline = System.Diagnostics.Stopwatch.StartNew();
            do
            {
                var info = (await handle.DescribeAsync()).Info;
                if (info.RunningActions.Count == running && info.NumActions == 1 &&
                    info.NumActionsSkippedOverlap == skipped)
                {
                    return info;
                }
                await Task.Delay(100);
            }
            while (deadline.Elapsed < TimeSpan.FromSeconds(10));

            throw new TimeoutException($"Expected {running} running and {skipped} skipped actions");
        }

        try
        {
            // 2. Trigger once and verify one action is running.
            await handle.TriggerAsync();
            await WaitForAsync(1, 0);

            // 3. Trigger again while the first action is running and verify the trigger is skipped due to overlap.
            await handle.TriggerAsync();
            var execution = Assert.IsType<ScheduleActionExecutionStartWorkflow>(
                (await WaitForAsync(1, 1)).RunningActions.Single());

            // 4. Unblock the workflow and verify one action was taken and one was skipped due to overlap.
            var workflowHandle = runner.Client.GetWorkflowHandle<MyWorkflow>(
                execution.WorkflowId, execution.FirstExecutionRunId);
            await workflowHandle.SignalAsync(wf => wf.UnblockAsync());
            await workflowHandle.GetResultAsync().WaitAsync(TimeSpan.FromSeconds(10));

            await WaitForAsync(0, 1);
            return null;
        }
        finally
        {
            await handle.DeleteAsync();
        }
    }
}
