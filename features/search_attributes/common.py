import asyncio
from datetime import timedelta
from typing import TypeVar
from uuid import uuid4

from temporalio import workflow
from temporalio.api.common.v1 import SearchAttributes
from temporalio.client import WorkflowHandle
from temporalio.common import (
    SearchAttributeKey,
    SearchAttributePair,
    TypedSearchAttributes,
)
from temporalio.converter import DataConverter
from temporalio.exceptions import ApplicationError
from temporalio.types import MethodAsyncNoParam

from harness.python.feature import Runner

KEYWORD = SearchAttributeKey.for_keyword("FeaturesKeyword")
NUMBER = SearchAttributeKey.for_int("FeaturesInt")
WorkflowType = TypeVar("WorkflowType")


def values(attrs: TypedSearchAttributes) -> tuple[str | None, int | None]:
    return attrs.get(KEYWORD), attrs.get(NUMBER)


def check_workflow_values(expected: tuple[str | None, int | None]) -> None:
    actual = values(workflow.info().typed_search_attributes)
    if actual != expected:
        raise ApplicationError(
            f"Expected workflow search attributes {expected}, got {actual}"
        )


async def start(
    runner: Runner, workflow_run: MethodAsyncNoParam[WorkflowType, None]
) -> WorkflowHandle:
    return await runner.client.start_workflow(
        workflow_run,
        id=str(uuid4()),
        task_queue=runner.task_queue,
        execution_timeout=timedelta(minutes=1),
        search_attributes=TypedSearchAttributes(
            [SearchAttributePair(KEYWORD, "old"), SearchAttributePair(NUMBER, 1)]
        ),
    )


async def check_stage(
    runner: Runner,
    handle: WorkflowHandle,
    expected: tuple[str | None, int | None],
) -> None:
    assert values((await handle.describe()).typed_search_attributes) == expected
    keyword, number = expected
    predicate = (
        "FeaturesKeyword IS NULL AND FeaturesInt IS NULL AND ExecutionStatus = 'Running'"
        if keyword is None
        else f"FeaturesKeyword = '{keyword}' AND FeaturesInt = {number}"
    )
    query = f"WorkflowId = '{handle.id}' AND {predicate}"
    try:
        async with asyncio.timeout(10):
            while True:
                async for item in runner.client.list_workflows(query):
                    if item.run_id == handle.first_execution_run_id:
                        return
                await asyncio.sleep(0.1)
    except TimeoutError as err:
        raise AssertionError(f"Visibility did not find the run: {query}") from err


async def history_values(
    attrs: SearchAttributes, *, keyword_only: bool = False
) -> tuple[object, ...]:
    keys = (KEYWORD,) if keyword_only else (KEYWORD, NUMBER)
    if keyword_only:
        assert NUMBER.name not in attrs.indexed_fields
    payloads = [attrs.indexed_fields[key.name] for key in keys]
    return tuple(await DataConverter.default.decode(payloads))


async def check_started(attrs: SearchAttributes) -> None:
    assert await history_values(attrs) == ("old", 1)
