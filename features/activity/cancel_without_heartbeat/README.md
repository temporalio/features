# Activity cancellation without heartbeating

Worker commands let a running activity receive cancellation without sending an
activity heartbeat.

# Detailed spec

1. **Start the activity**: Schedule a remote activity without eager dispatch,
   retries, or a heartbeat timeout. The activity signals that it has started
   and waits for cancellation without sending activity heartbeats.
2. **Request cancellation**: After receiving the start signal, the workflow
   cancels the activity and waits for it to finish.
3. **Confirm delivery**: The activity signals that it observed cancellation
   before returning a cancellation error. The workflow requires both the
   cancellation error and the activity's acknowledgment. A timeout does not
   count as cancellation.

PHP is skipped until PHP activities can observe cancellation without heartbeating.
