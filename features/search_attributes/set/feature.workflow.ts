import { checkWorkflowValues } from '../workflow';

export async function workflow(): Promise<void> {
  // 1. Workflow info
  checkWorkflowValues('old', 1);
}
