# Worker heartbeating

Workers send periodic heartbeats so the server can report which workers are running and when they last checked in.

# Detailed spec

Start a worker with a one-second heartbeat interval and a no-op workflow registered on the feature's task queue. Allow up to 30 seconds for the worker to appear and its heartbeat to advance.

1. **List workers**: Poll `ListWorkers` for the task queue and require a matching worker with a nonempty instance key.
2. **Describe the worker**: Call `DescribeWorker` with that instance key and verify that the response contains the same instance key and task queue. Record the heartbeat timestamp.
3. **Recurring heartbeat**: Poll `DescribeWorker` for the same instance until its heartbeat timestamp advances. Finding the worker once does not verify that it keeps sending heartbeats.

For PHP, set RoadRunner's `temporal.worker_heartbeat_interval`.
