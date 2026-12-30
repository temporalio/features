namespace search_attributes;

using Temporalio.Client;
using Temporalio.Common;
using Temporalio.Converters;
using Temporalio.Exceptions;
using Temporalio.Features.Harness;
using Temporalio.Workflows;

static class SearchAttributeChecks
{
    internal static readonly SearchAttributeKey<string> Keyword = SearchAttributeKey.CreateKeyword("FeaturesKeyword");
    internal static readonly SearchAttributeKey<long> Number = SearchAttributeKey.CreateLong("FeaturesInt");

    internal static WorkflowOptions StartOptions(Runner runner)
    {
        var options = runner.NewWorkflowOptions();
        options.TypedSearchAttributes = new SearchAttributeCollection.Builder()
            .Set(Keyword, "old").Set(Number, 1L).ToSearchAttributeCollection();
        return options;
    }

    internal static void CheckStarted(IReadOnlyCollection<Temporalio.Api.History.V1.HistoryEvent> events) =>
        CheckHistoryValues(events.First().WorkflowExecutionStartedEventAttributes.SearchAttributes, "old", 1L);

    internal static async Task CheckStageAsync(Runner runner, WorkflowHandle handle, string? keyword, long? number)
    {
        var description = await handle.DescribeAsync();
        Assert.Equal((keyword, number), Values(description.TypedSearchAttributes));

        var predicate = keyword == null
            ? "FeaturesKeyword IS NULL AND FeaturesInt IS NULL AND ExecutionStatus = 'Running'"
            : $"FeaturesKeyword = '{keyword}' AND FeaturesInt = {number}";
        var query = $"WorkflowId = '{handle.Id}' AND {predicate}";
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(10));
        try
        {
            while (true)
            {
                await foreach (var item in runner.Client.ListWorkflowsAsync(query).WithCancellation(timeout.Token))
                {
                    if (item.RunId == handle.FirstExecutionRunId)
                    {
                        return;
                    }
                }
                await Task.Delay(100, timeout.Token);
            }
        }
        catch (OperationCanceledException) when (timeout.IsCancellationRequested)
        {
            throw new TimeoutException($"Visibility did not find the run: {query}");
        }
    }

    private static (string?, long?) Values(SearchAttributeCollection attrs) =>
        (attrs.TryGetValue(Keyword, out var keyword) ? keyword : null,
            attrs.TryGetValue(Number, out var number) ? number : null);

    internal static void CheckHistoryValues(Temporalio.Api.Common.V1.SearchAttributes attrs, string? keyword, long? number)
    {
        var converter = DataConverter.Default.PayloadConverter;
        Assert.Equal(keyword, converter.ToValue<string?>(attrs.IndexedFields[Keyword.Name]));
        Assert.Equal(number, converter.ToValue<long?>(attrs.IndexedFields[Number.Name]));
    }

    internal static void CheckWorkflowValues(string? keyword, long? number)
    {
        if (Values(Workflow.TypedSearchAttributes) != (keyword, number))
        {
            throw new ApplicationFailureException("Unexpected typed workflow search attributes");
        }
    }
}
