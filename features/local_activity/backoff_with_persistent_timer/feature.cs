namespace local_activity.backoff_with_persistent_timer;

using Temporalio.Activities;
using Temporalio.Client;
using Temporalio.Exceptions;
using Temporalio.Features.Harness;
using Temporalio.Worker;
using Temporalio.Workflows;

class Feature : IFeature
{
    private static readonly TimeSpan RetryBackoff = TimeSpan.FromSeconds(4);

    public void ConfigureWorker(Runner runner, TemporalWorkerOptions options) =>
        options.AddWorkflow<MyWorkflow>().AddAllActivities(typeof(MyActivities), null);

    public async Task CheckResultAsync(Runner runner, WorkflowHandle handle)
    {
        Assert.Equal("retry-input:2", await handle.GetResultAsync<string>());
        var history = await handle.FetchHistoryAsync();
        var marker = history.Events.Select(e => e.MarkerRecordedEventAttributes).FirstOrDefault(
            attrs => attrs?.MarkerName == "core_local_activity" && attrs.Failure != null);
        Assert.True(marker != null, "no local activity failure marker recorded in history");
        var timer = history.Events.FirstOrDefault(
            e => e.TimerStartedEventAttributes?.StartToFireTimeout?.ToTimeSpan() == RetryBackoff &&
                e.TimerStartedEventAttributes.WorkflowTaskCompletedEventId == marker!.WorkflowTaskCompletedEventId);
        Assert.True(timer != null, "no retry backoff timer started in the same workflow task as the failure marker");
        Assert.True(
            history.Events.Any(e => e.TimerFiredEventAttributes?.StartedEventId == timer!.EventId),
            "retry backoff timer did not fire");
    }

    [Workflow]
    class MyWorkflow
    {
        [WorkflowRun]
        public Task<string> RunAsync() =>
            Workflow.ExecuteLocalActivityAsync(
                () => MyActivities.FailOnce("retry-input"),
                new()
                {
                    ScheduleToCloseTimeout = TimeSpan.FromMinutes(1),
                    LocalRetryThreshold = TimeSpan.FromSeconds(1),
                    RetryPolicy = new() { InitialInterval = RetryBackoff, MaximumAttempts = 2 },
                });
    }

    class MyActivities
    {
        [Activity]
        public static string FailOnce(string input)
        {
            var attempt = ActivityExecutionContext.Current.Info.Attempt;
            if (attempt == 1)
            {
                throw new ApplicationFailureException("first attempt fails");
            }
            return $"{input}:{attempt}";
        }
    }
}
