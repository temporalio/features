package callback_failure_caught

import (
	"sync"

	"github.com/temporalio/features/harness/go/harness"
	"go.temporal.io/sdk/workflow"
)

var Feature = harness.Feature{
	Workflows:                          Workflow,
	ExpectRunResult:                    "second call",
	DisableWorkflowPanicPolicyOverride: true,
}

var calledWorkflowIDs sync.Map

func Workflow(ctx workflow.Context) (result string, err error) {
	workflowID := workflow.GetInfo(ctx).WorkflowExecution.ID
	defer func() {
		if recover() != nil {
			result = "caught"
			err = nil
		}
	}()
	err = workflow.SideEffect(ctx, func(workflow.Context) any {
		if _, called := calledWorkflowIDs.LoadOrStore(workflowID, true); !called {
			panic("first call failed")
		}
		return "second call"
	}).Get(&result)
	return result, err
}
