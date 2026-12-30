# Setting typed search attributes

Set typed Search Attributes on workflow start so workflow code and clients can read the values and Visibility can find the execution. The client supplies the values when starting the workflow, so they appear in the `WorkflowExecutionStarted` event.

# Detailed spec

Start a workflow with the Keyword `FeaturesKeyword` set to `"old"` and the Int `FeaturesInt` set to `1`.

1. **Workflow info**: Read both keys through the workflow's typed Search Attributes API and verify the values.
2. **Describe and history**: Describe the same run and verify both values. Decode the Search Attributes on its `WorkflowExecutionStarted` event and verify both keys and values.
3. **Visibility**: Poll for up to 10 seconds for the execution by workflow ID and both attribute values. Require the matching run.

The embedded server registers both keys. On an external server, register `FeaturesKeyword` as Keyword and `FeaturesInt` as Int in the namespace before running this feature.