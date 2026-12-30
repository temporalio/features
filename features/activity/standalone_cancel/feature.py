import asyncio
import uuid
from datetime import timedelta

from temporalio import activity, workflow
from temporalio.client import (
    ActivityExecutionStatus,
    ActivityFailureError,
    WorkflowHandle,
)
from temporalio.common import RetryPolicy
from temporalio.exceptions import CancelledError

from harness.python.feature import Runner, register_feature


@workflow.defn
class Workflow:
    @workflow.run
    async def run(self) -> None:
        pass


@activity.defn
async def heartbeat_until_canceled() -> None:
    while True:
        activity.heartbeat("running")
        await asyncio.sleep(0.1)


async def start(runner: Runner) -> WorkflowHandle:
    # 1. Start the heartbeating standalone activity.
    handle = await runner.client.start_activity(
        heartbeat_until_canceled,
        id=str(uuid.uuid4()),
        task_queue=runner.task_queue,
        start_to_close_timeout=timedelta(minutes=1),
        heartbeat_timeout=timedelta(seconds=5),
        retry_policy=RetryPolicy(maximum_attempts=1),
    )

    # 2. Wait for a recorded heartbeat from the running activity.
    async with asyncio.timeout(30):
        while True:
            desc = await handle.describe()
            if (
                desc.status == ActivityExecutionStatus.RUNNING
                and desc.total_heartbeat_count > 0
            ):
                break
            await asyncio.sleep(0.1)

    # 3. Cancel the activity through its handle.
    await handle.cancel()

    # 4. Assert the handle result fails with cancellation.
    try:
        await handle.result()
    except ActivityFailureError as err:
        assert isinstance(err.cause, CancelledError), err.cause
    else:
        raise AssertionError("Expected an activity cancellation error")

    # 5. Assert the terminal status is Canceled.
    desc = await handle.describe()
    assert desc.status == ActivityExecutionStatus.CANCELED

    return await runner.start_single_parameterless_workflow()


register_feature(
    workflows=[Workflow],
    activities=[heartbeat_until_canceled],
    start=start,
)
