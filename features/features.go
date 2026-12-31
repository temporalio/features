package features

import (
	activity_basic_no_workflow_timeout "github.com/temporalio/features/features/activity/basic_no_workflow_timeout"
	activity_cancel_try_cancel "github.com/temporalio/features/features/activity/cancel_try_cancel"
	activity_retry_on_error "github.com/temporalio/features/features/activity/retry_on_error"
	activity_shutdown "github.com/temporalio/features/features/activity/shutdown"
	activity_standalone "github.com/temporalio/features/features/activity/standalone"
	bugs_go_activity_start_race "github.com/temporalio/features/features/bugs/go/activity_start_race"
	bugs_go_child_workflow_cancel_panic "github.com/temporalio/features/features/bugs/go/child_workflow_cancel_panic"
	build_id_versioning_activity_and_child_on_correct_version "github.com/temporalio/features/features/build_id_versioning/activity_and_child_on_correct_version"
	build_id_versioning_continues_as_new_on_correct_version "github.com/temporalio/features/features/build_id_versioning/continues_as_new_on_correct_version"
	build_id_versioning_only_appropriate_worker_gets_task "github.com/temporalio/features/features/build_id_versioning/only_appropriate_worker_gets_task"
	build_id_versioning_unversioned_worker_gets_unversioned_task "github.com/temporalio/features/features/build_id_versioning/unversioned_worker_gets_unversioned_task"
	build_id_versioning_unversioned_worker_no_task "github.com/temporalio/features/features/build_id_versioning/unversioned_worker_no_task"
	build_id_versioning_versions_added_while_worker_polling "github.com/temporalio/features/features/build_id_versioning/versions_added_while_worker_polling"
	child_workflow_result "github.com/temporalio/features/features/child_workflow/result"
	child_workflow_signal "github.com/temporalio/features/features/child_workflow/signal"
	client_http_proxy "github.com/temporalio/features/features/client/http_proxy"
	client_http_proxy_auth "github.com/temporalio/features/features/client/http_proxy_auth"
	continue_as_new_continue_as_same "github.com/temporalio/features/features/continue_as_new/continue_as_same"
	data_converter_binary "github.com/temporalio/features/features/data_converter/binary"
	data_converter_binary_protobuf "github.com/temporalio/features/features/data_converter/binary_protobuf"
	data_converter_codec "github.com/temporalio/features/features/data_converter/codec"
	data_converter_empty "github.com/temporalio/features/features/data_converter/empty"
	data_converter_failure "github.com/temporalio/features/features/data_converter/failure"
	data_converter_json "github.com/temporalio/features/features/data_converter/json"
	data_converter_json_protobuf "github.com/temporalio/features/features/data_converter/json_protobuf"
	deployment_versioning_aa_clean_old_deployments "github.com/temporalio/features/features/deployment_versioning/aa_clean_old_deployments"
	deployment_versioning_routing_auto_upgrade "github.com/temporalio/features/features/deployment_versioning/routing_auto_upgrade"
	deployment_versioning_routing_pinned "github.com/temporalio/features/features/deployment_versioning/routing_pinned"
	deployment_versioning_routing_with_override "github.com/temporalio/features/features/deployment_versioning/routing_with_override"
	deployment_versioning_routing_with_ramp "github.com/temporalio/features/features/deployment_versioning/routing_with_ramp"
	eager_activity_non_remote_activities_worker "github.com/temporalio/features/features/eager_activity/non_remote_activities_worker"
	eager_workflow_successful_start "github.com/temporalio/features/features/eager_workflow/successful_start"
	local_activity_backoff_with_persistent_timer "github.com/temporalio/features/features/local_activity/backoff_with_persistent_timer"
	local_activity_cancel_try_cancel "github.com/temporalio/features/features/local_activity/cancel_try_cancel"
	local_activity_complete_immediately "github.com/temporalio/features/features/local_activity/complete_immediately"
	nexus_async_cancellation "github.com/temporalio/features/features/nexus/async_cancellation"
	nexus_async_cancellation_abandon "github.com/temporalio/features/features/nexus/async_cancellation_abandon"
	nexus_async_cancellation_try_cancel "github.com/temporalio/features/features/nexus/async_cancellation_try_cancel"
	nexus_async_cancellation_wait_requested "github.com/temporalio/features/features/nexus/async_cancellation_wait_requested"
	nexus_async_operation_error "github.com/temporalio/features/features/nexus/async_operation_error"
	nexus_async_schedule_to_close_timeout "github.com/temporalio/features/features/nexus/async_schedule_to_close_timeout"
	nexus_async_start_to_close_timeout "github.com/temporalio/features/features/nexus/async_start_to_close_timeout"
	nexus_async_success "github.com/temporalio/features/features/nexus/async_success"
	nexus_operation_not_found "github.com/temporalio/features/features/nexus/operation_not_found"
	nexus_parallel_sync_operations "github.com/temporalio/features/features/nexus/parallel_sync_operations"
	nexus_schedule_to_close_timeout "github.com/temporalio/features/features/nexus/schedule_to_close_timeout"
	nexus_schedule_to_start_timeout "github.com/temporalio/features/features/nexus/schedule_to_start_timeout"
	nexus_service_not_found "github.com/temporalio/features/features/nexus/service_not_found"
	nexus_standalone_async_failure "github.com/temporalio/features/features/nexus/standalone/async_failure"
	nexus_standalone_async_success "github.com/temporalio/features/features/nexus/standalone/async_success"
	nexus_standalone_sync_failure "github.com/temporalio/features/features/nexus/standalone/sync_failure"
	nexus_standalone_sync_handler_error_non_retryable "github.com/temporalio/features/features/nexus/standalone/sync_handler_error_non_retryable"
	nexus_standalone_sync_success "github.com/temporalio/features/features/nexus/standalone/sync_success"
	nexus_sync_handler_error_non_retryable "github.com/temporalio/features/features/nexus/sync_handler_error_non_retryable"
	nexus_sync_operation_canceled "github.com/temporalio/features/features/nexus/sync_operation_canceled"
	nexus_sync_operation_error "github.com/temporalio/features/features/nexus/sync_operation_error"
	nexus_sync_operation_error_codec "github.com/temporalio/features/features/nexus/sync_operation_error_codec"
	nexus_sync_success "github.com/temporalio/features/features/nexus/sync_success"
	nexus_sync_success_codec "github.com/temporalio/features/features/nexus/sync_success_codec"
	nexus_sync_success_codec_retry "github.com/temporalio/features/features/nexus/sync_success_codec_retry"
	nexus_sync_unexpected_handler_error "github.com/temporalio/features/features/nexus/sync_unexpected_handler_error"
	query_successful_query "github.com/temporalio/features/features/query/successful_query"
	query_timeout_due_to_no_active_workers "github.com/temporalio/features/features/query/timeout_due_to_no_active_workers"
	query_unexpected_arguments "github.com/temporalio/features/features/query/unexpected_arguments"
	query_unexpected_query_type_name "github.com/temporalio/features/features/query/unexpected_query_type_name"
	query_unexpected_return_type "github.com/temporalio/features/features/query/unexpected_return_type"
	reset_reset_and_delete "github.com/temporalio/features/features/reset/reset_and_delete"
	schedule_backfill "github.com/temporalio/features/features/schedule/backfill"
	schedule_basic "github.com/temporalio/features/features/schedule/basic"
	schedule_cron "github.com/temporalio/features/features/schedule/cron"
	schedule_duplicate_error "github.com/temporalio/features/features/schedule/duplicate_error"
	schedule_pause "github.com/temporalio/features/features/schedule/pause"
	schedule_trigger "github.com/temporalio/features/features/schedule/trigger"
	serialization_context_activity_payloads "github.com/temporalio/features/features/serialization_context/activity_payloads"
	serialization_context_async_activity_completion "github.com/temporalio/features/features/serialization_context/async_activity_completion"
	serialization_context_child_workflow_payloads "github.com/temporalio/features/features/serialization_context/child_workflow_payloads"
	serialization_context_child_workflow_payloads_default_id "github.com/temporalio/features/features/serialization_context/child_workflow_payloads_default_id"
	serialization_context_continue_as_new "github.com/temporalio/features/features/serialization_context/continue_as_new"
	serialization_context_external_signal "github.com/temporalio/features/features/serialization_context/external_signal"
	serialization_context_failure "github.com/temporalio/features/features/serialization_context/failure"
	serialization_context_local_activity_payloads "github.com/temporalio/features/features/serialization_context/local_activity_payloads"
	serialization_context_workflow_payloads "github.com/temporalio/features/features/serialization_context/workflow_payloads"
	signal_external "github.com/temporalio/features/features/signal/external"
	system_nexus_signal_with_start "github.com/temporalio/features/features/system_nexus/signal_with_start"
	telemetry_metrics "github.com/temporalio/features/features/telemetry/metrics"
	update_activities "github.com/temporalio/features/features/update/activities"
	update_async_accepted "github.com/temporalio/features/features/update/async_accepted"
	update_basic "github.com/temporalio/features/features/update/basic"
	update_client_interceptor "github.com/temporalio/features/features/update/client_interceptor"
	update_deduplication "github.com/temporalio/features/features/update/deduplication"
	update_non_durable_reject "github.com/temporalio/features/features/update/non_durable_reject"
	update_self "github.com/temporalio/features/features/update/self"
	update_task_failure "github.com/temporalio/features/features/update/task_failure"
	update_validation_replay "github.com/temporalio/features/features/update/validation_replay"
	update_worker_restart "github.com/temporalio/features/features/update/worker_restart"
	worker_shutdown_poll_complete_on_shutdown "github.com/temporalio/features/features/worker_shutdown/poll_complete_on_shutdown"
	workflow_cancellation_reason "github.com/temporalio/features/features/workflow_cancellation/reason"
	harness "github.com/temporalio/features/harness/go/harness"
)

func init() {
	// Please keep list in alphabetical order
	harness.MustRegisterFeatures(
		activity_basic_no_workflow_timeout.Feature,
		activity_cancel_try_cancel.Feature,
		activity_retry_on_error.Feature,
		activity_shutdown.Feature,
		activity_standalone.Feature,
		bugs_go_activity_start_race.Feature,
		bugs_go_child_workflow_cancel_panic.Feature,
		build_id_versioning_activity_and_child_on_correct_version.Feature,
		build_id_versioning_continues_as_new_on_correct_version.Feature,
		build_id_versioning_only_appropriate_worker_gets_task.Feature,
		build_id_versioning_unversioned_worker_gets_unversioned_task.Feature,
		build_id_versioning_unversioned_worker_no_task.Feature,
		build_id_versioning_versions_added_while_worker_polling.Feature,
		child_workflow_result.Feature,
		child_workflow_signal.Feature,
		client_http_proxy.Feature,
		client_http_proxy_auth.Feature,
		continue_as_new_continue_as_same.Feature,
		data_converter_binary_protobuf.Feature,
		data_converter_binary.Feature,
		data_converter_codec.Feature,
		data_converter_empty.Feature,
		data_converter_failure.Feature,
		data_converter_json_protobuf.Feature,
		data_converter_json.Feature,
		deployment_versioning_aa_clean_old_deployments.Feature,
		deployment_versioning_routing_auto_upgrade.Feature,
		deployment_versioning_routing_pinned.Feature,
		deployment_versioning_routing_with_override.Feature,
		deployment_versioning_routing_with_ramp.Feature,
		eager_activity_non_remote_activities_worker.Feature,
		eager_workflow_successful_start.Feature,
		local_activity_backoff_with_persistent_timer.Feature,
		local_activity_cancel_try_cancel.Feature,
		local_activity_complete_immediately.Feature,
		nexus_async_cancellation.Feature,
		nexus_async_cancellation_abandon.Feature,
		nexus_async_cancellation_try_cancel.Feature,
		nexus_async_cancellation_wait_requested.Feature,
		nexus_async_operation_error.Feature,
		nexus_async_schedule_to_close_timeout.Feature,
		nexus_async_start_to_close_timeout.Feature,
		nexus_async_success.Feature,
		nexus_operation_not_found.Feature,
		nexus_parallel_sync_operations.Feature,
		nexus_schedule_to_close_timeout.Feature,
		nexus_schedule_to_start_timeout.Feature,
		nexus_service_not_found.Feature,
		nexus_standalone_async_failure.Feature,
		nexus_standalone_async_success.Feature,
		nexus_standalone_sync_failure.Feature,
		nexus_standalone_sync_handler_error_non_retryable.Feature,
		nexus_standalone_sync_success.Feature,
		nexus_sync_handler_error_non_retryable.Feature,
		nexus_sync_operation_canceled.Feature,
		nexus_sync_operation_error.Feature,
		nexus_sync_operation_error_codec.Feature,
		nexus_sync_success.Feature,
		nexus_sync_success_codec.Feature,
		nexus_sync_success_codec_retry.Feature,
		nexus_sync_unexpected_handler_error.Feature,
		query_successful_query.Feature,
		query_timeout_due_to_no_active_workers.Feature,
		query_unexpected_arguments.Feature,
		query_unexpected_query_type_name.Feature,
		query_unexpected_return_type.Feature,
		reset_reset_and_delete.Feature,
		schedule_backfill.Feature,
		schedule_basic.Feature,
		schedule_cron.Feature,
		schedule_duplicate_error.Feature,
		schedule_pause.Feature,
		schedule_trigger.Feature,
		serialization_context_activity_payloads.Feature,
		serialization_context_async_activity_completion.Feature,
		serialization_context_child_workflow_payloads.Feature,
		serialization_context_child_workflow_payloads_default_id.Feature,
		serialization_context_continue_as_new.Feature,
		serialization_context_external_signal.Feature,
		serialization_context_failure.Feature,
		serialization_context_local_activity_payloads.Feature,
		serialization_context_workflow_payloads.Feature,
		signal_external.Feature,
		system_nexus_signal_with_start.Feature,
		telemetry_metrics.Feature,
		update_activities.Feature,
		update_async_accepted.Feature,
		update_basic.Feature,
		update_deduplication.Feature,
		update_client_interceptor.Feature,
		update_non_durable_reject.Feature,
		update_self.Feature,
		update_task_failure.Feature,
		update_validation_replay.Feature,
		update_worker_restart.Feature,
		worker_shutdown_poll_complete_on_shutdown.Feature,
		workflow_cancellation_reason.Feature,
	)
}
