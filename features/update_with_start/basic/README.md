# Update-with-Start

Update-with-Start atomically starts a workflow execution (or attaches to an existing running execution based on `WorkflowIDConflictPolicy`) and delivers a workflow update.

# Detailed spec

Define a workflow that initializes state from its start input, accepts an update with a validator (rejecting invalid arguments), and completes on a signal. In class/struct-based SDKs where an update may execute before the workflow run method starts, initialize state from the start input in the workflow init hook.

Verify the following scenarios:

1. **New run**: Update-with-Start on a fresh workflow ID with `USE_EXISTING` starts a new execution and returns the update result.
2. **`USE_EXISTING`**: Update-with-Start targeting an already-running workflow attaches to the same run ID without applying the replacement start input.
3. **`FAIL`**: Update-with-Start targeting an already-running workflow fails with an already-started error and leaves the existing run untouched.
4. **Duplicate Update ID**: Sending two Update-with-Start calls with the same explicit Update ID applies the state change only once and returns the same result from both calls.
5. **Validator rejection**: A rejected update returns an error and records no `WorkflowExecutionUpdateAccepted` or `WorkflowExecutionUpdateRejected` event in history; the started workflow still completes cleanly when signaled.

