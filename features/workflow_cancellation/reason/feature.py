import asyncio

from temporalio import workflow
from temporalio.client import WorkflowHandle

from harness.python.feature import Runner, register_feature

CANCEL_REASON = "cancelled by the client"


@workflow.defn
class Workflow:
    @workflow.run
    async def run(self) -> str:
        try:
            await workflow.wait_condition(lambda: False)
        except asyncio.CancelledError:
            return workflow.cancellation_reason() or ""
        raise RuntimeError("wait_condition returned without a cancellation")


async def start_then_cancel(runner: Runner) -> WorkflowHandle:
    handle = await runner.start_single_parameterless_workflow()
    await handle.cancel(reason=CANCEL_REASON)
    return handle


register_feature(
    workflows=[Workflow],
    expect_run_result=CANCEL_REASON,
    start=start_then_cancel,
)
