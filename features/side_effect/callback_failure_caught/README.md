# Side effect callback failure in a catch block

The workflow code must not see the failure of a side effect callback, also when it catches all failures.

## Feature implementation

* The workflow calls a side effect in a block that catches all failures and returns `caught`.
* The callback fails on the first call and returns `second call` on the second call.
* The SDK fails the workflow task. The retried task calls the callback again.
* Confirm that the workflow result is `second call` and that the history replays.
