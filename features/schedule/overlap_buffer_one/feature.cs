namespace schedule.overlap_buffer_one;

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
        // 1. Create a paused BUFFER_ONE schedule with a blocking workflow.
        var handle = await runner.Client.CreateScheduleAsync(
            $"schedule-overlap-buffer-one-{Guid.NewGuid()}",
            new Schedule(
                Action: ScheduleActionStartWorkflow.Create(
                    (MyWorkflow wf) => wf.RunAsync(),
                    new(id: $"wf-{Guid.NewGuid()}", taskQueue: runner.WorkerOptions.TaskQueue!)),
                Spec: new() { Intervals = [new(Every: TimeSpan.FromHours(1))] })
            {
                Policy = new() { Overlap = ScheduleOverlapPolicy.BufferOne },
                State = new() { Paused = true },
            });

        async Task<Temporalio.Api.Schedule.V1.ScheduleInfo> WaitForAsync(
            int running, int actions, int buffered, int skipped)
        {
            var deadline = System.Diagnostics.Stopwatch.StartNew();
            do
            {
                var description = await runner.Client.WorkflowService.DescribeScheduleAsync(new()
                {
                    Namespace = runner.Client.Options.Namespace,
                    ScheduleId = handle.Id,
                });
                var info = description.Info;
                if (info is not null && info.RunningWorkflows.Count == running && info.ActionCount == actions &&
                    info.BufferSize == buffered && info.OverlapSkipped == skipped)
                {
                    return info;
                }
                await Task.Delay(100);
            }
            while (deadline.Elapsed < TimeSpan.FromSeconds(10));

            throw new TimeoutException(
                $"Expected {running} running, {actions} taken, {buffered} buffered, and {skipped} skipped actions");
        }

        async Task UnblockAsync(Temporalio.Api.Common.V1.WorkflowExecution execution)
        {
            var workflowHandle = runner.Client.GetWorkflowHandle<MyWorkflow>(
                execution.WorkflowId, execution.RunId);
            await workflowHandle.SignalAsync(wf => wf.UnblockAsync());
            await workflowHandle.GetResultAsync().WaitAsync(TimeSpan.FromSeconds(10));
        }

        try
        {
            // 2. Trigger once and verify one action is running.
            await handle.TriggerAsync();
            await WaitForAsync(1, 1, 0, 0);

            // 3. Trigger twice more while the first action is running.
            //    Verify one is buffered and one is skipped due to overlap.
            await handle.TriggerAsync();
            await WaitForAsync(1, 1, 1, 0);

            await handle.TriggerAsync();
            var first = (await WaitForAsync(1, 1, 1, 1)).RunningWorkflows.Single();

            // 4. Unblock the first workflow, verify the buffered action starts a new run, then unblock it.
            //    Verify two actions were taken, none are buffered, and one was skipped due to overlap.
            await UnblockAsync(first);

            var second = (await WaitForAsync(1, 2, 0, 1)).RunningWorkflows.Single();
            Assert.NotEqual(first.RunId, second.RunId);

            await UnblockAsync(second);

            await WaitForAsync(0, 2, 0, 1);
            return null;
        }
        finally
        {
            await handle.DeleteAsync();
        }
    }
}
