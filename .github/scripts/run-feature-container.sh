#!/usr/bin/env bash
set -euo pipefail

mode=$1
image_or_service=$2
shift 2

summary_args=()
if [[ -n "${GITHUB_STEP_SUMMARY:-}" ]]; then
  summary_dir=$(mktemp -d)
  summary_file=$summary_dir/summary.md
  touch "$summary_file"
  chmod a+rw "$summary_file"
  trap 'cat "$summary_file" >> "$GITHUB_STEP_SUMMARY" || true; rm -f "$summary_file"; rmdir "$summary_dir"' EXIT
  summary_args=(-v "$summary_file:/tmp/feature-summary.md" -e GITHUB_STEP_SUMMARY=/tmp/feature-summary.md)
fi

version_label='{{index .Config.Labels "io.temporal.sdk.version"}}'
ref_label='{{index .Config.Labels "io.temporal.sdk.repo-ref"}}'
case "$mode" in
  compose)
    compose=(docker compose -f ./dockerfiles/docker-compose.yml)
    image=$("${compose[@]}" config --format json | jq -er --arg service "$image_or_service" '.services[$service].image')
    ;;
  docker)
    image=$image_or_service
    ;;
  *)
    echo "Unknown feature container mode: $mode" >&2
    exit 2
    ;;
esac
if ! docker image inspect "$image" >/dev/null 2>&1; then
  docker pull "$image"
fi
sdk_version=$(docker image inspect --format "$version_label" "$image")
if [[ -z "$sdk_version" ]]; then
  sdk_version=$(docker image inspect --format "$ref_label" "$image")
fi
sdk_args=(-e "TEMPORAL_FEATURES_SDK_VERSION=$sdk_version")

if [[ "$mode" == compose ]]; then
  "${compose[@]}" run --rm -T "${summary_args[@]}" "${sdk_args[@]}" \
    -e "TEMPORAL_SERVER_IMAGE=temporaliotest/server:${IMAGE_TAG:-latest}" "$image_or_service"
else
  docker_args=()
  while [[ $# -gt 0 && $1 != -- ]]; do
    docker_args+=("$1")
    shift
  done
  if [[ $# -gt 0 ]]; then shift; fi
  docker run --rm -i "${summary_args[@]}" "${sdk_args[@]}" "${docker_args[@]}" "$image" "$@"
fi
