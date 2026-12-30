# Upserting typed search attributes

Workflow code upserts typed Search Attributes at runtime, and each call is recorded as an `UpsertWorkflowSearchAttributes` event.

# Detailed spec

An upsert must change only the keys in the call. Unsetting a key must remove it.

Start with the Keyword `FeaturesKeyword` set to `"old"` and the Int `FeaturesInt` set to `1`. Drive each stage separately so the first update is observed before the second.

1. **Overwrite**: Upsert only `FeaturesKeyword` to `"new"`. Verify in workflow info and Describe that the Keyword changed and the untouched Int is still `1`. Poll Visibility for the same run with those values.
2. **Unset**: Explicitly unset both keys. Verify they are absent from typed workflow info and Describe. Keep the workflow open and poll Visibility for the same run with both keys `IS NULL` and `ExecutionStatus = 'Running'`. Without the running check, the close record alone could satisfy the `IS NULL` predicates even if Visibility never indexed the unset while the run was open. After it matches, signal the workflow to finish and await its result.
3. **History**: Verify the initial values on `WorkflowExecutionStarted`. Verify exactly two ordered `UpsertWorkflowSearchAttributes` events: the first contains the new Keyword but not the untouched Int, and the second contains unset payloads for both keys.

Bound each Visibility poll to 10 seconds. The embedded server registers both keys. On an external server, register `FeaturesKeyword` as Keyword and `FeaturesInt` as Int in the namespace before running this feature.
