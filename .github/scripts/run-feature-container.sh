#!/usr/bin/env bash
# Runs a feature-test container while forwarding GitHub Actions step summaries
# and the image's SDK version metadata into the container.
#
# Usage:
#   run-feature-container.sh compose <service>
#   run-feature-container.sh docker <image> [docker-run-args...] [-- container-args...]
set -euo pipefail

mode=$1
image_or_service=$2
shift 2

# 1. Forward $GITHUB_STEP_SUMMARY into the container.
# Mount a world-writable file outside /tmp (avoiding /tmp's sticky bit for
# non-root container users), then append its contents back on exit.
summary_args=()
if [[ -n "${GITHUB_STEP_SUMMARY:-}" ]]; then
  summary_dir=$(mktemp -d)
  summary_file=$summary_dir/summary.md
  touch "$summary_file"
  chmod 0666 "$summary_file"
  trap 'cat "$summary_file" >> "$GITHUB_STEP_SUMMARY" || true; rm -f "$summary_file"; rmdir "$summary_dir"' EXIT
  summary_args=(-v "$summary_file:/feature-summary.md" -e GITHUB_STEP_SUMMARY=/feature-summary.md)
fi

# 2. Resolve the target image and read its SDK version/ref label so the runner
# inside the container can include it in the summary.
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

# 3. Run the container. In docker mode, arguments before `--` go to `docker run`
# and arguments after `--` are passed to the container entrypoint.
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
