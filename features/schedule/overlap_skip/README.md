# Schedule overlap policy: SKIP

When a schedule has overlap policy `SKIP`, a trigger that fires while a previous scheduled action is still running is skipped rather than starting a concurrent workflow.

1. Create a paused schedule with overlap policy `SKIP` whose workflow blocks until unblocked.
2. Trigger the schedule once and verify one action is running.
3. Trigger the schedule again while the first action is running and verify the second trigger is skipped due to overlap.
4. Unblock the running workflow and verify the schedule finishes with 1 action taken and 1 skipped due to overlap.
