namespace local_activity.cancel_try_cancel;

using Temporalio.Activities;
using Temporalio.Client;
using Temporalio.Exceptions;
using Temporalio.Features.Harness;
using Temporalio.Worker;
using Temporalio.Workflows;

class Feature : IFeature
{
    public void ConfigureWorker(Runner runner, TemporalWorkerOptions options) =>
        options.AddWorkflow<MyWorkflow>().AddAllActivities(new MyActivities(runner.Client));

    public async Task CheckResultAsync(Runner runner, WorkflowHandle handle)
    {
        Assert.Equal("cancelled", await handle.GetResultAsync<string>());
        var history = await handle.FetchHistoryAsync();
        Assert.False(
            history.Events.Any(e => e.ActivityTaskCancelRequestedEventAttributes != null),
            "unexpected server-side activity cancellation");
        Assert.True(
            history.Events.Any(e => e.MarkerRecordedEventAttributes is { MarkerName: "core_local_activity" } marker &&
                marker.Failure?.CanceledFailureInfo != null),
            "no cancelled local activity marker recorded in history");
    }

    [Workflow]
    class MyWorkflow
    {
        private bool started;
        private bool cancelled;

        [WorkflowRun]
        public async Task<string> RunAsync()
        {
            using var cancellation = CancellationTokenSource.CreateLinkedTokenSource(Workflow.CancellationToken);
            var execution = Workflow.ExecuteLocalActivityAsync(
                (MyActivities act) => act.CancellableActivityAsync(),
                new()
                {
                    ScheduleToCloseTimeout = TimeSpan.FromSeconds(45),
                    RetryPolicy = new() { MaximumAttempts = 1 },
                    CancellationType = ActivityCancellationType.TryCancel,
                    CancellationToken = cancellation.Token,
                });
            await Workflow.WaitConditionAsync(() => started);
            cancellation.Cancel();
            try
            {
                await execution;
                throw new ApplicationFailureException("expected local activity cancellation");
            }
            catch (ActivityFailureException e) when (e.InnerException is CanceledFailureException)
            {
            }
            await Workflow.WaitConditionAsync(() => cancelled);
            return "cancelled";
        }

        [WorkflowSignal]
        public async Task ActivityStartedAsync() => started = true;

        [WorkflowSignal]
        public async Task ActivityCancelledAsync() => cancelled = true;
    }

    class MyActivities(ITemporalClient client)
    {
        [Activity]
        public async Task CancellableActivityAsync()
        {
            var context = ActivityExecutionContext.Current;
            var workflow = client.GetWorkflowHandle<MyWorkflow, string>(context.Info.WorkflowId!, context.Info.WorkflowRunId);
            await workflow.SignalAsync(wf => wf.ActivityStartedAsync());
            try
            {
                await Task.Delay(Timeout.InfiniteTimeSpan, context.CancellationToken);
            }
            catch (OperationCanceledException) when (context.CancellationToken.IsCancellationRequested)
            {
            }
            await workflow.SignalAsync(wf => wf.ActivityCancelledAsync());
            await workflow.GetResultAsync();
        }
    }
}
