import { defineSearchAttributeKey } from '@temporalio/common';
import * as wf from '@temporalio/workflow';

export const keyword = defineSearchAttributeKey('FeaturesKeyword', 'KEYWORD');
export const number = defineSearchAttributeKey('FeaturesInt', 'INT');

export function checkWorkflowValues(expectedKeyword?: string, expectedNumber?: number): void {
  const attrs = wf.workflowInfo().typedSearchAttributes;
  if (attrs.get(keyword) !== expectedKeyword || attrs.get(number) !== expectedNumber) {
    throw wf.ApplicationFailure.nonRetryable('Unexpected typed workflow search attributes');
  }
}
