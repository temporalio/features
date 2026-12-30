namespace search_attributes.upsert;

using Temporalio.Client;
using Temporalio.Converters;
using Temporalio.Features.Harness;
using Temporalio.Worker;
using Temporalio.Workflows;

class Feature : IFeature
{
    public void ConfigureWorker(Runner runner, TemporalWorkerOptions options) =>
        options.AddWorkflow<UpsertWorkflow>();

    public async Task<WorkflowHandle?> ExecuteAsync(Runner runner)
    {
        var handle = await runner.Client.StartWorkflowAsync((UpsertWorkflow wf) => wf.RunAsync(), SearchAttributeChecks.StartOptions(runner));
        await SearchAttributeChecks.CheckStageAsync(runner, handle, "old", 1L);
        // 1. Overwrite
        await handle.ExecuteUpdateAsync(wf => wf.ChangeAsync(false));
        await SearchAttributeChecks.CheckStageAsync(runner, handle, "new", 1L);
        // 2. Unset while running
        await handle.ExecuteUpdateAsync(wf => wf.ChangeAsync(true));
        await SearchAttributeChecks.CheckStageAsync(runner, handle, null, null);
        // Signal only after Visibility shows both keys unset on the running execution.
        await handle.SignalAsync(wf => wf.FinishAsync());
        await handle.GetResultAsync();
        // 3. History
        var events = (await handle.FetchHistoryAsync()).Events;
        SearchAttributeChecks.CheckStarted(events);
        var updates = events.Select(e => e.UpsertWorkflowSearchAttributesEventAttributes)
            .Where(e => e != null).ToArray();
        Assert.Equal(2, updates.Length);
        var overwrite = updates[0].SearchAttributes.IndexedFields;
        Assert.False(overwrite.ContainsKey(SearchAttributeChecks.Number.Name));
        Assert.Equal("new", DataConverter.Default.PayloadConverter.ToValue<string>(overwrite[SearchAttributeChecks.Keyword.Name]));
        SearchAttributeChecks.CheckHistoryValues(updates[1].SearchAttributes, null, null);
        return handle;
    }

    [Workflow]
    public class UpsertWorkflow
    {
        private bool finished;

        [WorkflowRun]
        public async Task RunAsync()
        {
            SearchAttributeChecks.CheckWorkflowValues("old", 1L);
            // Keep the run open so the close record cannot mask an unindexed unset.
            await Workflow.WaitConditionAsync(() => finished);
        }

        [WorkflowUpdate]
        public Task ChangeAsync(bool unset)
        {
            if (unset)
            {
                // 2. Unset
                Workflow.UpsertTypedSearchAttributes(SearchAttributeChecks.Keyword.ValueUnset(), SearchAttributeChecks.Number.ValueUnset());
                SearchAttributeChecks.CheckWorkflowValues(null, null);
            }
            else
            {
                // 1. Overwrite
                Workflow.UpsertTypedSearchAttributes(SearchAttributeChecks.Keyword.ValueSet("new"));
                SearchAttributeChecks.CheckWorkflowValues("new", 1L);
            }
            return Task.CompletedTask;
        }

        [WorkflowSignal]
        public Task FinishAsync()
        {
            finished = true;
            return Task.CompletedTask;
        }
    }
}
