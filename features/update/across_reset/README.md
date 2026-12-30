# Update across workflow reset

Workflow Reset creates a new run of the same Workflow ID at a specified history boundary. Eligible Updates after that boundary are delivered to the new run and validated against its state.

Unlike reapplied signals, a reapplied Update keeps its Update ID and must be validated again against the reset run's state. If accepted, it completes exactly once, even if it was still in progress at reset time.

# Detailed spec

Define a workflow with a validator, an Update that increments workflow state, and signals that enable validation, release a blocked Update, and finish the workflow. In each scenario, start a new workflow and record its first `WorkflowTaskCompleted` event ID as the **reset point**, before sending any signal or Update. Reset the original run to the reset point, verify that the reset run has a different run ID and a `WorkflowTaskFailed` event with cause `RESET_WORKFLOW` at the reset point, and target that run explicitly. Do not resend the Update being tested.

1. **Reapplied and accepted:** Complete an Update on the original run, then reset to the reset point, which is before the Update was received. The reset run records `WorkflowExecutionUpdateAdmitted` with origin `REAPPLY`, then accepts and completes the same Update ID. After verifying the reapplied Update's result, send a new Update with a distinct ID to the reset run and verify that its result and the final workflow state reflect both Updates applied exactly once, in that order.
2. **Reapplied and rejected:** This scenario uses two Updates. After the reset point, signal the original run to allow Update A, which is otherwise invalid. The original run accepts and completes Update A. Then send Update B, which the original run's validator rejects. Reset to the reset point and exclude signals from reapplication, so the reset run never receives the signal. The reset run receives Update A again (`Admitted`, origin `REAPPLY`), but its validator now rejects A, so A is never accepted or completed. Update B does not appear in the reset run's history, because a rejected Update is not recorded. The reset run completes normally with unchanged state.
3. **Reset before Update completion:** Start an Update that waits for a release signal. Verify that the original run accepts it without completing it, then reset to the reset point. Verify that the reset run admits and accepts the same Update ID without completing it. Signal only the reset run to release the Update, then verify that it completes and changes state exactly once.
