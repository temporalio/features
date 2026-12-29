# frozen_string_literal: true

require 'securerandom'

require 'temporalio/client'
require 'temporalio/common_enums'
require 'temporalio/error'
require 'temporalio/workflow'

require 'harness'

class UpdateWithStartWorkflow < Temporalio::Workflow::Definition
  workflow_init
  def initialize(initial)
    @state = initial
    @counter = 0
    @finished = false
  end

  def execute(_initial)
    Temporalio::Workflow.wait_condition { @finished }
    "#{@state}:#{@counter}"
  end

  workflow_update
  def add(delta)
    @counter += delta
    "#{@state}:#{@counter}"
  end

  workflow_update_validator(:add)
  def validate_add(delta)
    return unless delta < 0

    raise Temporalio::Error::ApplicationError.new(
      "delta must be non-negative: #{delta}",
      type: 'InvalidDelta'
    )
  end

  workflow_signal
  def finish
    @finished = true
  end
end

start = proc do |client, task_queue, _feature|
  wf_id = "update-with-start-#{SecureRandom.uuid}"

  # 1. New run
  start_op1 = Temporalio::Client::WithStartWorkflowOperation.new(
    UpdateWithStartWorkflow,
    'start-1',
    id: wf_id,
    task_queue: task_queue,
    execution_timeout: 60,
    id_conflict_policy: Temporalio::WorkflowIDConflictPolicy::USE_EXISTING
  )
  res1 = client.execute_update_with_start_workflow(
    UpdateWithStartWorkflow.add,
    1,
    start_workflow_operation: start_op1
  )
  raise "Expected 'start-1:1', got #{res1.inspect}" unless res1 == 'start-1:1'

  run1 = start_op1.workflow_handle
  raise "Expected workflow id #{wf_id}, got #{run1.id}" unless run1.id == wf_id

  run1_id = run1.first_execution_run_id

  # 2. USE_EXISTING attaches to existing run without applying replacement start input
  start_op2 = Temporalio::Client::WithStartWorkflowOperation.new(
    UpdateWithStartWorkflow,
    'start-replacement',
    id: wf_id,
    task_queue: task_queue,
    execution_timeout: 60,
    id_conflict_policy: Temporalio::WorkflowIDConflictPolicy::USE_EXISTING
  )
  res2 = client.execute_update_with_start_workflow(
    UpdateWithStartWorkflow.add,
    2,
    start_workflow_operation: start_op2
  )
  raise "Expected 'start-1:3', got #{res2.inspect}" unless res2 == 'start-1:3'

  run2 = start_op2.workflow_handle
  unless run2.first_execution_run_id == run1_id
    raise "Expected same run ID #{run1_id}, got #{run2.first_execution_run_id}"
  end

  # 3. FAIL fails on already-running workflow and leaves it untouched
  start_op_fail = Temporalio::Client::WithStartWorkflowOperation.new(
    UpdateWithStartWorkflow,
    'start-fail',
    id: wf_id,
    task_queue: task_queue,
    execution_timeout: 60,
    id_conflict_policy: Temporalio::WorkflowIDConflictPolicy::FAIL
  )
  begin
    client.execute_update_with_start_workflow(
      UpdateWithStartWorkflow.add,
      10,
      start_workflow_operation: start_op_fail
    )
    raise 'Expected WorkflowAlreadyStartedError'
  rescue Temporalio::Error::WorkflowAlreadyStartedError
    # Expected
  end

  # 4. Duplicate Update ID applies the state change only once
  dedupe_update_id = 'update-with-start-dedupe'
  2.times do
    start_op_dedupe = Temporalio::Client::WithStartWorkflowOperation.new(
      UpdateWithStartWorkflow,
      'start-dedupe',
      id: wf_id,
      task_queue: task_queue,
      execution_timeout: 60,
      id_conflict_policy: Temporalio::WorkflowIDConflictPolicy::USE_EXISTING
    )
    res_dedupe = client.execute_update_with_start_workflow(
      UpdateWithStartWorkflow.add,
      5,
      id: dedupe_update_id,
      start_workflow_operation: start_op_dedupe
    )
    raise "Expected 'start-1:8', got #{res_dedupe.inspect}" unless res_dedupe == 'start-1:8'
  end

  # 5. Validator rejection returns an error and records no WorkflowExecutionUpdateAccepted event
  reject_wf_id = "update-with-start-reject-#{SecureRandom.uuid}"
  start_op_reject = Temporalio::Client::WithStartWorkflowOperation.new(
    UpdateWithStartWorkflow,
    'start-reject',
    id: reject_wf_id,
    task_queue: task_queue,
    execution_timeout: 60,
    id_conflict_policy: Temporalio::WorkflowIDConflictPolicy::FAIL
  )
  begin
    client.execute_update_with_start_workflow(
      UpdateWithStartWorkflow.add,
      -1,
      start_workflow_operation: start_op_reject
    )
    raise 'Expected WorkflowUpdateFailedError'
  rescue Temporalio::Error::WorkflowUpdateFailedError
    # Expected
  end

  reject_run = start_op_reject.workflow_handle
  reject_run.signal(UpdateWithStartWorkflow.finish)
  reject_res = reject_run.result
  raise "Expected 'start-reject:0', got #{reject_res.inspect}" unless reject_res == 'start-reject:0'

  reject_run.fetch_history_events.each do |event|
    if event.workflow_execution_update_accepted_event_attributes
      raise 'Expected no WorkflowExecutionUpdateAccepted event'
    end
    if event.workflow_execution_update_rejected_event_attributes
      raise 'Expected no WorkflowExecutionUpdateRejected event'
    end
  end

  run1.signal(UpdateWithStartWorkflow.finish)
  run1
end

check_result = proc do |handle, _feature|
  result = handle.result
  raise "Expected 'start-1:8', got #{result.inspect}" unless result == 'start-1:8'

  completed_updates = 0
  handle.fetch_history_events.each do |event|
    if event.workflow_execution_update_rejected_event_attributes
      raise 'Expected no WorkflowExecutionUpdateRejected event'
    end
    completed_updates += 1 if event.workflow_execution_update_completed_event_attributes
  end
  raise "Expected 3 completed updates, got #{completed_updates}" unless completed_updates == 3
end

Harness.register_feature(
  workflows: [UpdateWithStartWorkflow],
  start: start,
  check_result: check_result
)
