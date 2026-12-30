import * as assert from 'node:assert/strict';
import { setTimeout } from 'node:timers/promises';
import type { Client, WorkflowHandleWithFirstExecutionRunId } from '@temporalio/client';
import { defaultPayloadConverter, SearchAttributePair, TypedSearchAttributes } from '@temporalio/common';
import type { temporal } from '@temporalio/proto';
import { keyword, number } from './workflow';

const initial: SearchAttributePair[] = [
  { key: keyword, value: 'old' },
  { key: number, value: 1 },
];

export const startOptions = { typedSearchAttributes: initial };

function checkValues(attrs: TypedSearchAttributes, expectedKeyword?: string, expectedNumber?: number): void {
  assert.equal(attrs.get(keyword), expectedKeyword);
  assert.equal(attrs.get(number), expectedNumber);
}

export async function checkStage(
  client: Client,
  handle: WorkflowHandleWithFirstExecutionRunId,
  expectedKeyword?: string,
  expectedNumber?: number,
): Promise<void> {
  checkValues((await handle.describe()).typedSearchAttributes, expectedKeyword, expectedNumber);

  const predicate =
    expectedKeyword === undefined
      ? "FeaturesKeyword IS NULL AND FeaturesInt IS NULL AND ExecutionStatus = 'Running'"
      : `FeaturesKeyword = '${expectedKeyword}' AND FeaturesInt = ${expectedNumber}`;
  const query = `WorkflowId = '${handle.workflowId}' AND ${predicate}`;
  const deadline = Date.now() + 10_000;
  while (Date.now() < deadline) {
    const found = await client.connection.withDeadline(deadline, async () => {
      for await (const execution of client.workflow.list({ query })) {
        if (execution.runId === handle.firstExecutionRunId) return true;
      }
      return false;
    });
    if (found) return;
    await setTimeout(100);
  }
  assert.fail(`Visibility did not find the run: ${query}`);
}

export function checkHistoryValues(
  attrs: temporal.api.common.v1.ISearchAttributes | null | undefined,
  expectedKeyword: string | null,
  expectedNumber?: number | null,
): void {
  const fields = attrs?.indexedFields;
  const keywordPayload = fields?.[keyword.name];
  const numberPayload = fields?.[number.name];
  assert.ok(keywordPayload);
  assert.equal(defaultPayloadConverter.fromPayload(keywordPayload) ?? null, expectedKeyword);
  if (expectedNumber === undefined) {
    assert.equal(numberPayload, undefined);
  } else {
    assert.ok(numberPayload);
    assert.equal(defaultPayloadConverter.fromPayload(numberPayload) ?? null, expectedNumber);
  }
}
