# Workflow cancellation reason

A client can cancel a workflow with a reason, and the workflow can read that reason.

This feature:

- starts a workflow that waits for a cancellation request
- cancels the workflow from the client with a reason
- verifies that the workflow returns the reason it received

# Detailed spec

The client sends the reason in `RequestCancelWorkflowExecutionRequest.reason`. The server records it as
`WorkflowExecutionCancelRequestedEventAttributes.cause`, and the SDK gives it to the workflow code.
