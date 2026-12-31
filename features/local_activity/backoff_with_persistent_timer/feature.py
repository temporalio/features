from datetime import timedelta

from temporalio import activity, workflow
from temporalio.client import WorkflowHandle
from temporalio.common import RetryPolicy
from temporalio.exceptions import ApplicationError

from harness.python.feature import Runner, register_feature

RETRY_BACKOFF = timedelta(seconds=4)


@activity.defn
async def fail_once(input_value: str) -> str:
    attempt = activity.info().attempt
    if attempt == 1:
        raise ApplicationError("first attempt fails")
    return f"{input_value}:{attempt}"


@workflow.defn
class Workflow:
    @workflow.run
    async def run(self) -> str:
        return await workflow.execute_local_activity(
            fail_once,
            "retry-input",
            schedule_to_close_timeout=timedelta(minutes=1),
            local_retry_threshold=timedelta(seconds=1),
            retry_policy=RetryPolicy(
                initial_interval=RETRY_BACKOFF, maximum_attempts=2
            ),
        )


async def check_result(runner: Runner, handle: WorkflowHandle) -> None:
    assert await handle.result() == "retry-input:2"
    events = (await handle.fetch_history()).events
    marker = next(
        (
            e.marker_recorded_event_attributes
            for e in events
            if e.marker_recorded_event_attributes.marker_name == "core_local_activity"
            and e.marker_recorded_event_attributes.HasField("failure")
        ),
        None,
    )
    assert marker is not None, "no local activity failure marker recorded in history"
    timer = next(
        (
            e
            for e in events
            if e.HasField("timer_started_event_attributes")
            and e.timer_started_event_attributes.start_to_fire_timeout.ToTimedelta()
            == RETRY_BACKOFF
            and e.timer_started_event_attributes.workflow_task_completed_event_id
            == marker.workflow_task_completed_event_id
        ),
        None,
    )
    assert timer is not None, (
        "no retry backoff timer started in the same workflow task as the failure marker"
    )
    assert any(
        e.timer_fired_event_attributes.started_event_id == timer.event_id
        for e in events
    ), "retry backoff timer did not fire"


register_feature(
    workflows=[Workflow], activities=[fail_once], check_result=check_result
)
