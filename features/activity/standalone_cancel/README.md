# Standalone activity cancellation

A client cancels a running standalone activity without a workflow.

Each feature:

1. Starts a standalone activity on the feature task queue that heartbeats until canceled, with heartbeat and start-to-close timeouts.
2. Polls describe with a deadline until the activity is running and has recorded a heartbeat.
3. Cancels the activity through its handle.
4. Asserts that getting the handle result fails with the SDK's cancellation error.
5. Describes the execution and confirms the terminal `Canceled` status.

Requires a server with the dynamic config `frontend.activityAPIsEnabled=true`, enabled in `dockerfiles/dynamicconfig/docker.yaml`.
