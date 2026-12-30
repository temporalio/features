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
    reapplied_and_accepted(client, task_queue)
    reapplied_and_rejected(client, task_queue)
    reset_before_completion(client, task_queue)
  end

  def self.reapplied_and_accepted(client, task_queue)
    original, boundary = start_run(client, task_queue)
    assert_equal(2, original.execute_update(Workflow.add, 2, false, id: UPDATE_ID))

    # Reset to before the original Update, then wait for it without resending it.
    reset = reset_run(client, original, boundary)
    wait_for_acceptance(reset)
    assert_equal(2, reset.update_handle(UPDATE_ID).result)
    assert_equal(7, reset.execute_update(Workflow.add, 5, false, id: FOLLOW_UP_ID))
    assert_equal(7, finish_run(reset))

    # History distinguishes the reapplied Update from the fresh one and proves their order.
    updates = read_updates(reset)
    assert_equal([UPDATE_ID, FOLLOW_UP_ID].sort, updates.keys.sort)
    reapplied = updates.fetch(UPDATE_ID)
    fresh = updates.fetch(FOLLOW_UP_ID)
    assert_equal(true, boundary < reapplied.admitted && reapplied.admitted < reapplied.accepted)
    assert_equal(true, reapplied.accepted < reapplied.completed && reapplied.completed < fresh.accepted)
    assert_equal(0, fresh.admitted)
    assert_equal(true, fresh.accepted < fresh.completed)
  end

  def self.reapplied_and_rejected(client, task_queue)
    # On the original run, the signal allows Update A to complete but does not allow Update B.
    original, boundary = start_run(client, task_queue)
    original.signal(Workflow.enable)
    wait_until('enable signal was not processed') { original.query(Workflow.enabled) }
    assert_equal(-2, original.execute_update(Workflow.add, -2, false, id: UPDATE_ID))
    check_original_rejection(original)
    updates = read_updates(original)
    assert_equal([UPDATE_ID], updates.keys)
    update_a = updates.fetch(UPDATE_ID)
    assert_equal(0, update_a.admitted)
    assert_equal(true, boundary < update_a.accepted && update_a.accepted < update_a.completed)

    # Exclude the signal from reapplication so Update A is invalid on the reset run.
    reset = reset_run(client, original, boundary, :RESET_REAPPLY_EXCLUDE_TYPE_SIGNAL)
    assert_equal(0, finish_run(reset))

    # Check the closed run: A was readmitted but never accepted or completed, and B is absent.
    updates = read_updates(reset)
    assert_equal([UPDATE_ID], updates.keys)
    reapplied = updates.fetch(UPDATE_ID)
    assert_equal(true, reapplied.admitted > boundary)
    assert_equal(0, reapplied.accepted)
    assert_equal(0, reapplied.completed)
  end

  def self.reset_before_completion(client, task_queue)
    # Leave the Update accepted but incomplete on the original run.
    original, boundary = start_run(client, task_queue)
    original.start_update(Workflow.add, 3, true,
                          wait_for_stage: Temporalio::Client::WorkflowUpdateWaitStage::ACCEPTED, id: UPDATE_ID)
    updates = read_updates(original)
    assert_equal([UPDATE_ID], updates.keys)
    in_flight = updates.fetch(UPDATE_ID)
    assert_equal(0, in_flight.admitted)
    assert_equal(true, in_flight.accepted > boundary)
    assert_equal(0, in_flight.completed)

    # The same Update must still be incomplete after acceptance on the reset run.
    reset = reset_run(client, original, boundary)
    wait_for_acceptance(reset)
    reapplied = read_updates(reset).fetch(UPDATE_ID)
    assert_equal(true, boundary < reapplied.admitted && reapplied.admitted < reapplied.accepted)
    assert_equal(0, reapplied.completed)

    # Release only the reset run and verify that the Update changes state once.
    reset.signal(Workflow.release)
    assert_equal(3, reset.update_handle(UPDATE_ID).result)
    assert_equal(3, finish_run(reset))
    updates = read_updates(reset)
    assert_equal([UPDATE_ID], updates.keys)
    assert_equal(true, updates.fetch(UPDATE_ID).completed > reapplied.accepted)
    reset
  end

  def self.start_run(client, task_queue)
    started = client.start_workflow(Workflow, id: SecureRandom.uuid, task_queue: task_queue, execution_timeout: 60)
    original = client.workflow_handle(started.id, run_id: started.first_execution_run_id)
    boundary = wait_until('initial task did not complete') do
      original.fetch_history_events.find(&:workflow_task_completed_event_attributes)
    end.event_id
    [original, boundary]
  end

  def self.reset_run(client, original, boundary, *excludes)
    request = Temporalio::Api::WorkflowService::V1::ResetWorkflowExecutionRequest.new(
      namespace: client.namespace,
      workflow_execution: Temporalio::Api::Common::V1::WorkflowExecution.new(
        workflow_id: original.id, run_id: original.run_id
      ),
      reason: 'verify Update reapplication',
      request_id: SecureRandom.uuid,
      workflow_task_finish_event_id: boundary,
      reset_reapply_exclude_types: excludes
    )
    reset_id = client.workflow_service.reset_workflow_execution(request).run_id
    raise 'Expected a new run ID from reset' if reset_id.empty? || reset_id == original.run_id

    reset = client.workflow_handle(original.id, run_id: reset_id)
    event = wait_until('reset marker was not recorded') do
      reset.fetch_history_events.find { |evt| evt.event_id == boundary }
    end
    failure = event.workflow_task_failed_event_attributes
    assert_equal(:WORKFLOW_TASK_FAILED_CAUSE_RESET_WORKFLOW, failure&.cause)
    assert_equal(original.run_id, failure.base_run_id)
    assert_equal(reset_id, failure.new_run_id)
    reset
  end

  def self.wait_for_acceptance(handle)
    wait_until('reapplied Update was not accepted') do
      handle.fetch_history_events.find do |evt|
        evt.workflow_execution_update_accepted_event_attributes&.protocol_instance_id == UPDATE_ID
      end
    end
  end

  def self.finish_run(handle)
    handle.signal(Workflow.finish)
    handle.result(follow_runs: false)
  end

  def self.check_original_rejection(handle)
    handle.execute_update(Workflow.add, 0, false, id: REJECTED_ID)
    raise 'Expected the original Update to be rejected'
  rescue Temporalio::Error::WorkflowUpdateFailedError => e
    assert_equal('InvalidDelta', e.cause.type)
  end

  UpdateEvents = Struct.new(:admitted, :accepted, :completed)

  def self.read_updates(handle)
    updates = Hash.new { |hash, id| hash[id] = UpdateEvents.new(0, 0, 0) }
    accepted = {}
    handle.fetch_history_events.each do |evt|
      if (admission = evt.workflow_execution_update_admitted_event_attributes)
        assert_equal(:UPDATE_ADMITTED_EVENT_ORIGIN_REAPPLY, admission.origin)
        events = updates[admission.request.meta.update_id]
        assert_equal(0, events.admitted)
        events.admitted = evt.event_id
      end
      if (acceptance = evt.workflow_execution_update_accepted_event_attributes)
        events = updates[acceptance.protocol_instance_id]
        assert_equal(0, events.accepted)
        events.accepted = evt.event_id
        accepted[evt.event_id] = events
      end
      if (outcome = evt.workflow_execution_update_completed_event_attributes)
        events = accepted.fetch(outcome.accepted_event_id)
        assert_equal(0, events.completed)
        events.completed = evt.event_id
      end
      raise 'Unexpected Update rejection event' if evt.workflow_execution_update_rejected_event_attributes
    end
    updates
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
