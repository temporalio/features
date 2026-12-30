import asyncio
from datetime import timedelta

from temporalio import activity, workflow
from temporalio.client import WorkflowHandle
from temporalio.common import RetryPolicy
from temporalio.exceptions import ActivityError, ApplicationError, CancelledError

from harness.python.feature import Runner, register_feature


@activity.defn
async def cancellable_activity() -> None:
    info = activity.info()
    assert info.workflow_id is not None
    handle = activity.client().get_workflow_handle(
        info.workflow_id, run_id=info.workflow_run_id
    )
    try:
        await handle.signal(Workflow.activity_started)
        await activity.wait_for_cancelled()
    except asyncio.CancelledError:
        pass
    assert activity.is_cancelled()
    await handle.signal(Workflow.activity_cancelled)
    await handle.result()


@workflow.defn
class Workflow:
    def __init__(self) -> None:
        self._started = False
        self._cancelled = False

    @workflow.signal
    def activity_started(self) -> None:
        self._started = True

    @workflow.signal
    def activity_cancelled(self) -> None:
        self._cancelled = True

    @workflow.run
    async def run(self) -> str:
        handle = workflow.start_local_activity(
            cancellable_activity,
            schedule_to_close_timeout=timedelta(seconds=45),
            retry_policy=RetryPolicy(maximum_attempts=1),
            cancellation_type=workflow.ActivityCancellationType.TRY_CANCEL,
        )
        await workflow.wait_condition(lambda: self._started)
        handle.cancel()
        try:
            await handle
        except ActivityError as err:
            if not isinstance(err.cause, CancelledError):
                raise
        else:
            raise ApplicationError("expected local activity cancellation")
        await workflow.wait_condition(lambda: self._cancelled)
        return "cancelled"


async def check_result(runner: Runner, handle: WorkflowHandle) -> None:
    assert await handle.result() == "cancelled"
    events = (await handle.fetch_history()).events
    assert not any(
        e.HasField("activity_task_cancel_requested_event_attributes") for e in events
    ), "unexpected server-side activity cancellation"
    assert any(
        e.marker_recorded_event_attributes.marker_name == "core_local_activity"
        and e.marker_recorded_event_attributes.failure.HasField("canceled_failure_info")
        for e in events
    ), "no cancelled local activity marker recorded in history"


register_feature(
    workflows=[Workflow], activities=[cancellable_activity], check_result=check_result
)
