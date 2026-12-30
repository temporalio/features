from datetime import timedelta

from temporalio import activity, workflow
from temporalio.client import WorkflowHandle

from harness.python.feature import Runner, register_feature


@activity.defn
async def echo() -> str:
    return "echo"


@workflow.defn
class Workflow:
    @workflow.run
    async def run(self) -> str:
        return await workflow.execute_local_activity(
            echo, start_to_close_timeout=timedelta(minutes=1)
        )


async def check_result(runner: Runner, handle: WorkflowHandle) -> None:
    assert await handle.result() == "echo"
    first_completed_id = None
    async for event in handle.fetch_history_events():
        if first_completed_id is None and event.HasField(
            "workflow_task_completed_event_attributes"
        ):
            first_completed_id = event.event_id
        marker = event.marker_recorded_event_attributes
        if marker.marker_name == "core_local_activity":
            assert first_completed_id is not None, (
                "no completed workflow task before the local activity marker"
            )
            assert marker.workflow_task_completed_event_id == first_completed_id, (
                "local activity marker was not recorded by the first completed workflow task"
            )
            return
    raise AssertionError("no local activity marker recorded in history")


register_feature(workflows=[Workflow], activities=[echo], check_result=check_result)
