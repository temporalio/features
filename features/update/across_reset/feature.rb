# frozen_string_literal: true

require 'securerandom'

require 'temporalio/client'
require 'temporalio/error'
require 'temporalio/workflow'

require 'harness'

class UpdateAcrossResetWorkflow < Temporalio::Workflow::Definition
  def initialize
    @count = 0
    @enabled = @released = @finished = false
  end

  def execute
    Temporalio::Workflow.wait_condition { @finished }
    @count
  end

  workflow_signal
  def enable
    @enabled = true
  end

  workflow_query_attr_reader :enabled

  workflow_signal
  def release
    @released = true
  end

  workflow_signal
  def finish
    @finished = true
  end

  workflow_update
  def add(delta, blocked)
    Temporalio::Workflow.wait_condition { @released } if blocked
    @count += delta
  end

  workflow_update_validator :add
  def validate_add(delta, blocked) # rubocop:disable Lint/UnusedMethodArgument -- Validator parameters must match the Update.
    return unless delta.zero? || (delta.negative? && !@enabled)

    raise Temporalio::Error::ApplicationError.new('invalid delta', type: 'InvalidDelta', non_retryable: true)
  end
end

class UpdateAcrossResetChecks
  UPDATE_ID = 'test-update'
  REJECTED_ID = 'rejected-on-original'
  FOLLOW_UP_ID = 'follow-up'
  Workflow = UpdateAcrossResetWorkflow

  def self.run(client, task_queue)
    # 1. Reapplied and accepted (delta 2)
    # 2. Reapplied and rejected (delta -2)
    # 3. Reset before Update completion (delta 3)
    [2, -2, 3].map { |delta| run_scenario(client, task_queue, delta) }.last
  end

  def self.run_scenario(client, task_queue, delta)
    reject = delta.negative?
    blocked = delta == 3
    started = client.start_workflow(Workflow, id: SecureRandom.uuid, task_queue: task_queue, execution_timeout: 60)
    original_id = started.first_execution_run_id
    original = client.workflow_handle(started.id, run_id: original_id)
    boundary = wait_until('initial task did not complete') do
      original.fetch_history_events.find(&:workflow_task_completed_event_attributes)
    end.event_id

    # 2. Enable Update A on the original run.
    if reject
      original.signal(Workflow.enable)
      wait_until('enable signal was not processed') { original.query(Workflow.enabled) }
    end
    # 3. Wait for acceptance without completing the Update.
    if blocked
      original.start_update(Workflow.add, delta, true,
                            wait_for_stage: Temporalio::Client::WorkflowUpdateWaitStage::ACCEPTED, id: UPDATE_ID)
    else
      assert_equal(delta, original.execute_update(Workflow.add, delta, false, id: UPDATE_ID))
    end
    # 2. Verify that the original run rejects Update B.
    check_original_rejection(original) if reject
    check_history(original, completed: !blocked, rejected: false)

    request = Temporalio::Api::WorkflowService::V1::ResetWorkflowExecutionRequest.new(
      namespace: client.namespace,
      workflow_execution: Temporalio::Api::Common::V1::WorkflowExecution.new(
        workflow_id: original.id, run_id: original_id
      ),
      reason: 'verify Update reapplication',
      request_id: SecureRandom.uuid,
      workflow_task_finish_event_id: boundary,
      # 2. Exclude the enable signal so the reset run rejects Update A.
      reset_reapply_exclude_types: reject ? [:RESET_REAPPLY_EXCLUDE_TYPE_SIGNAL] : []
    )
    reset_id = client.workflow_service.reset_workflow_execution(request).run_id
    raise 'Expected a new run ID from reset' if reset_id.empty? || reset_id == original_id

    handle = client.workflow_handle(original.id, run_id: reset_id)
    marker = [boundary, original_id, reset_id]
    follow_up = !reject && !blocked
    expected = reject ? 0 : delta
    unless reject
      wait_until('reapplied Update was not accepted') do
        handle.fetch_history_events.find do |event|
          event.workflow_execution_update_accepted_event_attributes&.protocol_instance_id == UPDATE_ID
        end
      end
      # 3. Verify the Update is still pending before releasing it on the reset run.
      if blocked
        check_history(handle, completed: false, rejected: false, marker: marker)
        handle.signal(Workflow.release)
      end
      assert_equal(delta, handle.update_handle(UPDATE_ID).result)
    end
    # 1. Send a fresh Update after the reapplied Update completes.
    if follow_up
      expected += 5
      assert_equal(expected, handle.execute_update(Workflow.add, 5, false, id: FOLLOW_UP_ID))
    end
    handle.signal(Workflow.finish)
    assert_equal(expected, handle.result(follow_runs: false))
    check_history(handle, completed: !reject, rejected: reject, marker: marker, follow_up: follow_up)
    handle
  end

  def self.check_original_rejection(handle)
    handle.execute_update(Workflow.add, 0, false, id: REJECTED_ID)
    raise 'Expected the original Update to be rejected'
  rescue Temporalio::Error::WorkflowUpdateFailedError => e
    assert_equal('InvalidDelta', e.cause.type)
  end

  def self.check_history(handle, completed:, rejected:, marker: nil, follow_up: false)
    reset = admitted = accepted = completion = 0
    follow_up_accepted = follow_up_completed = 0
    handle.fetch_history_events.each do |evt|
      if marker && evt.event_id == marker[0]
        failure = evt.workflow_task_failed_event_attributes
        assert_equal(:WORKFLOW_TASK_FAILED_CAUSE_RESET_WORKFLOW, failure&.cause)
        assert_equal(marker[1], failure.base_run_id)
        assert_equal(marker[2], failure.new_run_id)
        reset = evt.event_id
      end
      if (admission = evt.workflow_execution_update_admitted_event_attributes)
        assert_equal(UPDATE_ID, admission.request.meta.update_id)
        assert_equal(:UPDATE_ADMITTED_EVENT_ORIGIN_REAPPLY, admission.origin)
        assert_equal(0, admitted)
        admitted = evt.event_id
      end
      if (acceptance = evt.workflow_execution_update_accepted_event_attributes)
        if acceptance.protocol_instance_id == FOLLOW_UP_ID
          assert_equal(true, follow_up)
          assert_equal(0, follow_up_accepted)
          follow_up_accepted = evt.event_id
          next
        end
        assert_equal(UPDATE_ID, acceptance.protocol_instance_id)
        assert_equal(0, accepted)
        accepted = evt.event_id
      end
      if (outcome = evt.workflow_execution_update_completed_event_attributes)
        if follow_up_accepted.positive? && outcome.accepted_event_id == follow_up_accepted
          assert_equal(0, follow_up_completed)
          follow_up_completed = evt.event_id
          next
        end
        assert_equal(accepted, outcome.accepted_event_id)
        assert_equal(0, completion)
        completion = evt.event_id
      end
      raise 'Unexpected Update rejection event' if evt.workflow_execution_update_rejected_event_attributes
    end
    assert_equal(marker&.first || 0, reset)
    raise 'Unexpected admission history' unless marker ? admitted > reset : admitted.zero?
    raise 'Unexpected acceptance history' unless rejected ? accepted.zero? : accepted > admitted
    raise 'Unexpected completion history' unless completed ? completion > accepted : completion.zero?
    return unless follow_up
    return if completion < follow_up_accepted && follow_up_accepted < follow_up_completed

    raise 'Unexpected follow-up Update history'
  end

  def self.wait_until(message)
    deadline = Process.clock_gettime(Process::CLOCK_MONOTONIC) + 30
    loop do
      result = yield
      return result if result
      raise message if Process.clock_gettime(Process::CLOCK_MONOTONIC) >= deadline

      sleep(0.1)
    end
  end

  def self.assert_equal(expected, actual)
    raise "Expected #{expected.inspect}, got #{actual.inspect}" unless expected == actual
  end
end

Harness.register_feature(
  workflows: [UpdateAcrossResetWorkflow],
  start: proc { |client, task_queue, _feature| UpdateAcrossResetChecks.run(client, task_queue) }
)
