package callback_failure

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

func Workflow(ctx workflow.Context) (string, error) {
	workflowID := workflow.GetInfo(ctx).WorkflowExecution.ID
	var result string
	err := workflow.SideEffect(ctx, func(workflow.Context) any {
		if _, called := calledWorkflowIDs.LoadOrStore(workflowID, true); !called {
			panic("first call failed")
		}
		return "second call"
	}).Get(&result)
	return result, err
}
