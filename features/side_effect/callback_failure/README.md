# Side effect callback failure

A side effect callback can fail. The SDK must not record a result for a failed callback.

## Feature implementation

* The workflow calls a side effect and does not catch the failure.
* The callback fails on the first call and returns `second call` on the second call.
* The SDK fails the workflow task. The retried task calls the callback again.
* Confirm that the workflow result is `second call`.
