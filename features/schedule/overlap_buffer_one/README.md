# Schedule overlap policy: BUFFER_ONE

When a schedule has overlap policy `BUFFER_ONE`, a trigger that fires while a previous scheduled action is still running is buffered (up to one action). Any additional trigger while the buffer is full is skipped. The buffered action starts once the running action completes.

1. Create a paused schedule with overlap policy `BUFFER_ONE` whose workflow blocks until unblocked.
2. Trigger the schedule once and verify one action is running.
3. Trigger twice more while the first action is running; verify the second trigger is buffered (`buffer_size == 1`) and the third is skipped due to overlap.
4. Unblock the first workflow, verify the buffered action starts as a new run, then unblock it and verify 2 actions taken, 0 buffered, and 1 skipped due to overlap.
