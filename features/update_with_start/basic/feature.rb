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
    return unless delta.negative?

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

module UpdateWithStartHelpers
  def self.start_op(wf_id, task_queue, input, conflict_policy)
    Temporalio::Client::WithStartWorkflowOperation.new(
      UpdateWithStartWorkflow,
      input,
      id: wf_id,
      task_queue: task_queue,
      execution_timeout: 60,
      id_conflict_policy: conflict_policy
    )
  end

  def self.verify_fail_policy(client, wf_id, task_queue)
    op = start_op(wf_id, task_queue, 'start-fail', Temporalio::WorkflowIDConflictPolicy::FAIL)
    client.execute_update_with_start_workflow(UpdateWithStartWorkflow.add, 10, start_workflow_operation: op)
    raise 'Expected WorkflowAlreadyStartedError'
  rescue Temporalio::Error::WorkflowAlreadyStartedError
    nil
  end

  def self.verify_deduplication(client, wf_id, task_queue)
    2.times do
      op = start_op(wf_id, task_queue, 'start-dedupe', Temporalio::WorkflowIDConflictPolicy::USE_EXISTING)
      res = client.execute_update_with_start_workflow(
        UpdateWithStartWorkflow.add, 5, id: 'update-with-start-dedupe', start_workflow_operation: op
      )
      raise "Expected 'start-1:8', got #{res.inspect}" unless res == 'start-1:8'
    end
  end

  def self.verify_validator_rejection(client, task_queue)
    reject_wf_id = "update-with-start-reject-#{SecureRandom.uuid}"
    op = start_op(reject_wf_id, task_queue, 'start-reject', Temporalio::WorkflowIDConflictPolicy::FAIL)
    begin
      client.execute_update_with_start_workflow(UpdateWithStartWorkflow.add, -1, start_workflow_operation: op)
      raise 'Expected WorkflowUpdateFailedError'
    rescue Temporalio::Error::WorkflowUpdateFailedError => e
      unless e.cause.is_a?(Temporalio::Error::ApplicationError) && e.cause.type == 'InvalidDelta'
        raise "Expected ApplicationError(InvalidDelta), got #{e.cause.inspect}"
      end
    end

    reject_run = op.workflow_handle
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
  end
end

start = proc do |client, task_queue, _feature|
  wf_id = "update-with-start-#{SecureRandom.uuid}"

  # 1. New run
  op1 = UpdateWithStartHelpers.start_op(
    wf_id, task_queue, 'start-1', Temporalio::WorkflowIDConflictPolicy::USE_EXISTING
  )
  res1 = client.execute_update_with_start_workflow(UpdateWithStartWorkflow.add, 1, start_workflow_operation: op1)
  raise "Expected 'start-1:1', got #{res1.inspect}" unless res1 == 'start-1:1'

  run1 = op1.workflow_handle
  raise "Expected workflow id #{wf_id}, got #{run1.id}" unless run1.id == wf_id
  raise 'Expected non-empty run ID' if run1.first_execution_run_id.nil? || run1.first_execution_run_id.empty?

  # 2. USE_EXISTING attaches to existing run without applying replacement start input
  op2 = UpdateWithStartHelpers.start_op(
    wf_id, task_queue, 'start-replacement', Temporalio::WorkflowIDConflictPolicy::USE_EXISTING
  )
  res2 = client.execute_update_with_start_workflow(UpdateWithStartWorkflow.add, 2, start_workflow_operation: op2)
  raise "Expected 'start-1:3', got #{res2.inspect}" unless res2 == 'start-1:3'

  run2 = op2.workflow_handle
  unless run2.first_execution_run_id == run1.first_execution_run_id
    raise "Expected same run ID #{run1.first_execution_run_id}, got #{run2.first_execution_run_id}"
  end

  # 3. FAIL fails on already-running workflow and leaves it untouched
  UpdateWithStartHelpers.verify_fail_policy(client, wf_id, task_queue)

  # 4. Duplicate Update ID applies the state change only once
  UpdateWithStartHelpers.verify_deduplication(client, wf_id, task_queue)

  # 5. Validator rejection returns an error and records no WorkflowExecutionUpdateAccepted event
  UpdateWithStartHelpers.verify_validator_rejection(client, task_queue)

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
