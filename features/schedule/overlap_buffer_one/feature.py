import asyncio
import uuid
from datetime import timedelta

from temporalio import workflow
from temporalio.client import (
    Schedule,
    ScheduleActionExecutionStartWorkflow,
    ScheduleActionStartWorkflow,
    ScheduleInfo,
    ScheduleIntervalSpec,
    ScheduleOverlapPolicy,
    SchedulePolicy,
    ScheduleSpec,
    ScheduleState,
    WorkflowHandle,
)

from harness.python.feature import Runner, register_feature


@workflow.defn
class Workflow:
    def __init__(self) -> None:
        self.unblocked = False

    @workflow.run
    async def run(self) -> None:
        await workflow.wait_condition(lambda: self.unblocked)

    @workflow.signal
    def unblock(self) -> None:
        self.unblocked = True


async def start(runner: Runner) -> WorkflowHandle:
    # 1. Create a paused BUFFER_ONE schedule with a blocking workflow.
    handle = await runner.client.create_schedule(
        str(uuid.uuid4()),
        Schedule(
            action=ScheduleActionStartWorkflow(
                Workflow.run, id=str(uuid.uuid4()), task_queue=runner.task_queue
            ),
            spec=ScheduleSpec(
                intervals=[ScheduleIntervalSpec(every=timedelta(hours=1))]
            ),
            policy=SchedulePolicy(overlap=ScheduleOverlapPolicy.BUFFER_ONE),
            state=ScheduleState(paused=True),
        ),
    )

    async def wait_for(
        running: int, actions: int, buffered: int, skipped: int
    ) -> ScheduleInfo:
        async with asyncio.timeout(10):
            while True:
                description = await handle.describe()
                info = description.info
                if (
                    len(info.running_actions) == running
                    and info.num_actions == actions
                    and description.raw_description.info.buffer_size == buffered
                    and info.num_actions_skipped_overlap == skipped
                ):
                    return info
                await asyncio.sleep(0.1)

    async def unblock(
        execution: ScheduleActionExecutionStartWorkflow,
    ) -> WorkflowHandle:
        workflow_handle = runner.client.get_workflow_handle(
            execution.workflow_id, run_id=execution.first_execution_run_id
        )
        await workflow_handle.signal(Workflow.unblock)
        await workflow_handle.result()
        return workflow_handle

    try:
        # 2. Trigger once and verify one action is running.
        await handle.trigger()
        await wait_for(1, 1, 0, 0)

        # 3. Trigger twice more while the first action is running.
        #    Verify one is buffered and one is skipped due to overlap.
        await handle.trigger()
        await wait_for(1, 1, 1, 0)

        await handle.trigger()
        first = (await wait_for(1, 1, 1, 1)).running_actions[0]
        assert isinstance(first, ScheduleActionExecutionStartWorkflow)

        # 4. Unblock the first workflow, verify the buffered action starts a new run, then unblock it.
        #    Verify two actions were taken, none are buffered, and one was skipped due to overlap.
        await unblock(first)

        second = (await wait_for(1, 2, 0, 1)).running_actions[0]
        assert isinstance(second, ScheduleActionExecutionStartWorkflow)
        assert first.first_execution_run_id != second.first_execution_run_id

        second_handle = await unblock(second)

        await wait_for(0, 2, 0, 1)
        return second_handle
    finally:
        await handle.delete()


register_feature(workflows=[Workflow], start=start)
