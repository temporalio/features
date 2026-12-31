import asyncio
from datetime import timedelta

from temporalio import activity, workflow
from temporalio.common import RetryPolicy
from temporalio.exceptions import ActivityError, ApplicationError, CancelledError
from temporalio.runtime import Runtime, TelemetryConfig

from harness.python.feature import register_feature


@workflow.defn
class Workflow:
    def __init__(self) -> None:
        self._started = False
        self._canceled = False

    @workflow.run
    async def run(self) -> None:
        result = workflow.start_activity(
            wait_for_cancellation,
            start_to_close_timeout=timedelta(seconds=30),
            retry_policy=RetryPolicy(maximum_attempts=1),
            cancellation_type=workflow.ActivityCancellationType.WAIT_CANCELLATION_COMPLETED,
        )
        await workflow.wait_condition(lambda: self._started)
        result.cancel()
        try:
            await result
            raise ApplicationError("Expected activity cancellation error")
        except ActivityError as err:
            if not isinstance(err.cause, CancelledError):
                raise

        try:
            await workflow.wait_condition(
                lambda: self._canceled, timeout=timedelta(seconds=5)
            )
        except asyncio.TimeoutError as err:
            raise ApplicationError("Activity did not acknowledge cancellation") from err

    @workflow.signal
    def activity_started(self) -> None:
        self._started = True

    @workflow.signal
    def activity_canceled(self) -> None:
        self._canceled = True


@activity.defn
async def wait_for_cancellation() -> None:
    info = activity.info()
    assert info.workflow_id and info.workflow_run_id
    handle = activity.client().get_workflow_handle(
        info.workflow_id, run_id=info.workflow_run_id
    )
    await handle.signal(Workflow.activity_started)
    try:
        await activity.wait_for_cancelled()
    except asyncio.CancelledError as err:
        details = activity.cancellation_details()
        if details is None or not details.cancel_requested or details.timed_out:
            raise ApplicationError(
                f"Expected a cancellation request, not a timeout: {details}",
                non_retryable=True,
            ) from err
        await handle.signal(Workflow.activity_canceled)
        raise


if not workflow.unsafe.in_sandbox():
    register_feature(
        workflows=[Workflow],
        activities=[wait_for_cancellation],
        worker_config={"disable_eager_activity_execution": True},
        additional_client_config={
            "runtime": Runtime(
                telemetry=TelemetryConfig(),
                worker_heartbeat_interval=timedelta(seconds=1),
            ),
        },
    )
