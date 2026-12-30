from temporalio import workflow
from temporalio.client import WorkflowHandle

from features.search_attributes.common import (
    check_stage,
    check_started,
    check_workflow_values,
    start,
)
from harness.python.feature import Runner, register_feature


@workflow.defn
class SetWorkflow:
    @workflow.run
    async def run(self) -> None:
        # 1. Workflow info
        check_workflow_values(("old", 1))


async def start_workflow(runner: Runner) -> WorkflowHandle:
    return await start(runner, SetWorkflow.run)


async def check_result(runner: Runner, handle: WorkflowHandle) -> None:
    await handle.result()
    # 2. Describe; 3. Visibility
    await check_stage(runner, handle, ("old", 1))
    # 2. History
    events = (await handle.fetch_history()).events
    await check_started(
        events[0].workflow_execution_started_event_attributes.search_attributes
    )


register_feature(
    workflows=[SetWorkflow], start=start_workflow, check_result=check_result
)
