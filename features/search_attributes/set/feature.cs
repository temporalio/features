namespace search_attributes.set;

using Temporalio.Client;
using Temporalio.Features.Harness;
using Temporalio.Worker;
using Temporalio.Workflows;

class Feature : IFeature
{
    public void ConfigureWorker(Runner runner, TemporalWorkerOptions options) =>
        options.AddWorkflow<SetWorkflow>();

    public async Task<WorkflowHandle?> ExecuteAsync(Runner runner)
    {
        var handle = await runner.Client.StartWorkflowAsync((SetWorkflow wf) => wf.RunAsync(), SearchAttributeChecks.StartOptions(runner));
        await handle.GetResultAsync();
        // 2. Describe; 3. Visibility
        await SearchAttributeChecks.CheckStageAsync(runner, handle, "old", 1L);
        // 2. History
        var events = (await handle.FetchHistoryAsync()).Events;
        SearchAttributeChecks.CheckStarted(events);
        return handle;
    }

    [Workflow]
    public class SetWorkflow
    {
        [WorkflowRun]
        public Task RunAsync()
        {
            // 1. Workflow info
            SearchAttributeChecks.CheckWorkflowValues("old", 1L);
            return Task.CompletedTask;
        }
    }
}
