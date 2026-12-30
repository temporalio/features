# frozen_string_literal: true

require 'securerandom'

require 'temporalio/client'
require 'temporalio/workflow'

require 'harness'

class ScheduleOverlapBufferOneWorkflow < Temporalio::Workflow::Definition
  def execute
    Temporalio::Workflow.wait_condition { @unblocked }
  end

  workflow_signal
  def unblock
    @unblocked = true
  end
end

start = proc do |client, task_queue, _feature|
  # 1. Create a paused BUFFER_ONE schedule with a blocking workflow.
  schedule_type = Temporalio::Client::Schedule
  handle = client.create_schedule(
    SecureRandom.uuid,
    schedule_type.new(
      action: schedule_type::Action::StartWorkflow.new(
        ScheduleOverlapBufferOneWorkflow, id: SecureRandom.uuid, task_queue: task_queue
      ),
      spec: schedule_type::Spec.new(intervals: [schedule_type::Spec::Interval.new(every: 3600)]),
      policy: schedule_type::Policy.new(overlap: schedule_type::OverlapPolicy::BUFFER_ONE),
      state: schedule_type::State.new(paused: true)
    )
  )

  wait_for = lambda do |running, actions, buffered, skipped|
    deadline = Process.clock_gettime(Process::CLOCK_MONOTONIC) + 10
    loop do
      description = handle.describe
      info = description.info
      break info if info.running_actions.size == running && info.num_actions == actions &&
                    description.raw_description.info.buffer_size == buffered &&
                    info.num_actions_skipped_overlap == skipped

      if Process.clock_gettime(Process::CLOCK_MONOTONIC) >= deadline
        raise "Expected #{running} running, #{actions} taken, #{buffered} buffered, and #{skipped} skipped actions"
      end

      sleep 0.1
    end
  end

  unblock = lambda do |execution|
    workflow_handle = client.workflow_handle(execution.workflow_id, run_id: execution.first_execution_run_id)
    workflow_handle.signal(ScheduleOverlapBufferOneWorkflow.unblock)
    workflow_handle.result
    workflow_handle
  end

  begin
    # 2. Trigger once and verify one action is running.
    handle.trigger
    wait_for.call(1, 1, 0, 0)

    # 3. Trigger twice more while the first action is running.
    #    Verify one is buffered and one is skipped due to overlap.
    handle.trigger
    wait_for.call(1, 1, 1, 0)

    handle.trigger
    first = wait_for.call(1, 1, 1, 1).running_actions.first

    # 4. Unblock the first workflow, verify the buffered action starts a new run, then unblock it.
    #    Verify two actions were taken, none are buffered, and one was skipped due to overlap.
    unblock.call(first)

    second = wait_for.call(1, 2, 0, 1).running_actions.first
    raise 'Expected a different workflow run' if first.first_execution_run_id == second.first_execution_run_id

    second_handle = unblock.call(second)

    wait_for.call(0, 2, 0, 1)
    second_handle
  ensure
    handle.delete
  end
end

Harness.register_feature(workflows: [ScheduleOverlapBufferOneWorkflow], start: start)
