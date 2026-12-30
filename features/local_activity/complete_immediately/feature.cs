namespace local_activity.complete_immediately;

using Temporalio.Activities;
using Temporalio.Client;
using Temporalio.Features.Harness;
using Temporalio.Worker;
using Temporalio.Workflows;

class Feature : IFeature
{
    public void ConfigureWorker(Runner runner, TemporalWorkerOptions options) =>
        options.AddWorkflow<MyWorkflow>().AddAllActivities(typeof(MyActivities), null);

    public async Task CheckResultAsync(Runner runner, WorkflowHandle handle)
    {
        Assert.Equal("echo", await handle.GetResultAsync<string>());
        var history = await handle.FetchHistoryAsync();
        var firstCompleted = history.Events.FirstOrDefault(e => e.WorkflowTaskCompletedEventAttributes != null);
        Assert.True(firstCompleted != null, "no completed workflow task recorded in history");
        var marker = history.Events.Select(e => e.MarkerRecordedEventAttributes).FirstOrDefault(
            attrs => attrs?.MarkerName == "core_local_activity");
        Assert.True(marker != null, "no local activity marker recorded in history");
        Assert.True(
            marker!.WorkflowTaskCompletedEventId == firstCompleted!.EventId,
            "local activity marker was not recorded by the first completed workflow task");
    }

    [Workflow]
    class MyWorkflow
    {
        [WorkflowRun]
        public Task<string> RunAsync() =>
            Workflow.ExecuteLocalActivityAsync(
                () => MyActivities.Echo(),
                new() { StartToCloseTimeout = TimeSpan.FromMinutes(1) });
    }

    class MyActivities
    {
        [Activity]
        public static string Echo() => "echo";
    }
}
