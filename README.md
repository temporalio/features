## Temporal Features

This repository contains snippets for many Temporal features written in different Temporal SDK languages. This also
contains a runner and language-specific harnesses to confirm feature behavior across versions.

These features serve several purposes:

- Ensure parity across SDKs by having same-feature snippets adjacent to one another
- Confirm feature behavior across SDK versions
- Confirm history across SDK versions
- Document features in different SDKs
- Easy-to-use environment for writing quick workflows in all languages/versions
- Verify feature compatibility across different server setups

## Building

With latest [Go](https://golang.org/) installed, run:

```
go build -o temporal-features # or temporal-features.exe on Windows
```

## Running

Prerequisites:

Install versions of these runtimes and package managers that are compatible with the checked-in project files
and lockfiles:

- [Go](https://golang.org/)
- [JDK](https://adoptium.net/)
- [Node](https://nodejs.org)
- [uv](https://docs.astral.sh/uv/)
- [.NET](https://dotnet.microsoft.com)
- [PHP](https://www.php.net/) / [Composer](https://getcomposer.org/)
- [Ruby](https://www.ruby-lang.org/)
- [Rust](https://rustup.rs/) and `protoc` for Rust preparation; see [Rust SDK](#rust-sdk).

Command:

    temporal-features run --lang LANG [--version VERSION] [PATTERN...]

Note, `go run .` can be used in place of `go build` + `temporal-features` to save on the build step.

`LANG` can be `go`, `java`, `ts`, `php`, `py`, `cs`, `rb`, or `rs` (`rust` is an alias).
`VERSION` is per SDK. If omitted, TypeScript/Ruby/Python SDK
dependencies resolve to the latest available release. Other languages follow their
repository configuration and package manager; Rust uses its checked-in default
Cargo package and lockfile.

`VERSION` may also be a path to a local checkout of the matching SDK repository. This is useful for sanity checking a
feature against unreleased SDK changes before cutting a release:

```bash
go run . run --lang go --version ../sdk-go --no-history-check worker_shutdown/poll_complete_on_shutdown
```

`PATTERN` must match either the features relative directory _or_ the relative directory + `/feature.<ext>` via
[Go path match rules](https://pkg.go.dev/path#Match) which notably does not include recursive depth matching. If
`PATTERN` arguments are not present, the default is to run all features.

Several other options are available, some of which are described below. Run `temporal-features run --help` to see all
options.

### Preparing

By default when using `run` and a version, a temporary directory is created with a temporary project, the project is
built, and then the features are run. To separate the steps, the `prepare` command can be used to prebuild the project
in a directory. Then `run` can use the `--prepared-dir` to reference that directory.

The command to prepare is:

    temporal-features prepare --lang LANG --version VERSION --dir DIR

The version may be omitted to use the language's default dependency selection described above. The directory is a simple string name of a not-yet-existing directory to be created directly
beneath this SDK features directory. That same directory value can then be provided as `--prepared-dir` to `run`. When
using a prepared directory on `run`, a version cannot be specified.

### Rust SDK

[`harness/rust/Cargo.toml`](harness/rust/Cargo.toml) is a normal Cargo package. Its exact
`temporalio-sdk` dependency defines the default SDK release, and `Cargo.lock` retains the graph.
Install [rustup](https://rustup.rs/), the `protoc` version specified in that manifest's
`package.metadata.harness`, and a C/C++ linker toolchain (`build-essential` on Debian/Ubuntu).
Cargo automatically selects the compiler and development components from
[`rust-toolchain.toml`](harness/rust/rust-toolchain.toml); no `RUSTUP_TOOLCHAIN` override is needed.
Go must satisfy `go.mod`.

For local development, run directly in `harness/rust`:

```sh
cd harness/rust
cargo fmt -- --check
cargo test --locked
cargo clippy --locked -- -D warnings
```

Rust-analyzer can load this Cargo package directly, without `prepare`. When opening the repository
root, select `harness/rust/Cargo.toml` as a linked project if your editor does not discover it.

Local paths must contain the SDK workspace's `crates/` tree; include a slash to distinguish
them from release versions. Every preparation starts with the checked-in lockfile. Baseline
builds use `--locked`; other selections update the copied lockfile as needed without changing
the original. Cargo output is shared in `harness/rust/target` by default; `CARGO_TARGET_DIR`
overrides it (relative paths resolve from the prepared package). The executable is copied,
not removed from the cache. Prepared binaries are host-native; the outer CLI still needs
the repository's feature files and configuration.

### Building docker images

The CLI supports building docker images from [prepared](#preparing) features.

There are 2 types of image builds supported, by SDK version or by git repository ref as shown below:

```
./temporal-features build-image --lang go --repo-ref master
```

The built image will be tagged with `features:go-master`

```
./temporal-features build-image --lang go --version v1.13.1
```

The built image will be tagged with `features:go-1.13.1`

- To tag as latest minor, pass `--semver-latest minor`, this will add the `go-1.13` tag.
- To tag as latest major, pass `--semver-latest major`, this will add the `go-1.13`, `go-1` and `go` tags.

### External Server and Namespace

By default, a [CLI Dev Server](https://github.com/temporalio/cli/#start-the-server) is dynamically started at runtime to handle all
feature runs and a namespace is dynamically generated. To not start the embedded server, use `--server` to specify the
address of a server to use. Similarly, to not use a dynamic namespace (that may not be registered on the external
server), use `--namespace`.

Note: features under `features/nexus/` are not supported against Temporal Cloud — they
require `OperatorService.CreateNexusEndpoint`, which is only exposed on self-hosted
servers (e.g. the dev server).

### Feature inventory and outcomes

```sh
go run . list --json
go run . list --json --lang ruby 'worker_shutdown/*'
go run . run --lang go --report /tmp/go-features.json activity/standalone
```

The inventory includes one row per feature, SDK language, and variant. An empty
variant is the default run. The runner recognizes ordinary implementations by
their `feature.<language>` files and cross-language features by
`crossLanguage: true` in their config. Inventory rows are discovered before SDK
selection or version checks. `implemented` records whether the source file exists.
`applicability` is `applicable` for existing implementations by default and
`unknown` for missing implementations unless the config declares otherwise.

Both `run` and `run-cross-language` accept `--report <path>` or the
`FEATURES_REPORT_PATH` environment variable. GitHub Actions publishes
`feature-inventory` and uploads `feature-outcomes-*` for the feature jobs that
run the CLI from the checkout, including failed test steps. Each result includes
the selected SDK versions and the server version when available. The report
also includes the features checkout revision. A cross-language result covers the
driver and its selected participants together.

Outcomes are `PASSED`, `FAILED`, `SKIPPED`, and `MISSING_REPORT`. A legacy harness
that produces no summary leaves its feature outcomes as `MISSING_REPORT` when
there is no observed feature failure. Skips include a reason. Failures include
commands to rerun from the recorded revision. The rerun command selects the
feature and uses its configured variants. A runner-level error records the error
and command for the original selection.

### History Checking

History files are present at `features/<path/to/feature>/history/history.<lang>.<version>.json`. By default, three
history checks are performed:

1. Specific languages use their replayers to replay the just-executed workflow's history to confirm it works.
2. Specific languages use their replayers to replay all history files with versions <= the current version to confirm it
   works.
3. The primary runner scrubs the history of the just-executed workflow of all execution-dependent values. Then it
   compares the exact events to all similarly-scrubbed history files.

Currently there are not ways for features to opt out of specific history checks. To opt out of all history checking for
a specific run, use `--no-history-check`.

## Cross-language features

A feature with `"crossLanguage": true` in its `config.json` has a conventional
`driver/` Go program and ordinary `feature.<language>` participants. Run these
features with their own subcommand:

```sh
go run . run-cross-language tracing/encoded_headers
```

The runner discovers participants from the files, prepares each participating SDK
once, and supplies the driver with prepared harness commands, a server, namespace,
and unique task-queue prefix through `FEATURE_CROSS_LANGUAGE`. The
`harness/go/crosslanguage` package reads this manifest and invokes harnesses in
`client` or `worker` roles. Workers announce readiness before clients are run.
The driver chooses scenarios, pairs, and assertions. A nonzero driver exit fails
the feature in the normal summary.

Use repeated `--sdk-version language=version-or-local-checkout` options to select
SDKs independently. For example:

```sh
go run . run-cross-language --sdk-version cs=1.22.0 --sdk-version ts=1.26.0 tracing/encoded_headers
```

Use repeated `--sdk-language` options to prepare only selected participants, without
changing the driver's pair selection. For example:

```sh
ENCODED_HEADERS_PAIRS=cs:ts go run . run-cross-language --sdk-language cs --sdk-language ts --sdk-version cs=1.22.0 --sdk-version ts=1.26.0 tracing/encoded_headers
```

Go, Java, Python, Ruby, Rust, .NET and TypeScript harnesses expose separate roles.
See the feature's README for which roles its participants support and its
feature-specific scenario filters. Cross-language features own their
history assertions and do not use the single-language history comparison/generation
mechanism. This subcommand exposes SDK selection, server/namespace/TLS options,
and temporary-build retention, but not history-generation or prepared-directory flags.
Use `run` or `prepare` with `--lang` for single-language features.

## Writing Features

Developers can write workflows and activities that represent a SDK "feature". These are organized into directories under
the `features/` directory.

In addition to code for the feature, there are configuration settings that can be set in `config.json`. The possible
settings are:

- `contract` - Optional description of the behavior under test.
- `applicability` - Optional map keyed by SDK language code. Each entry declares a
  `status` of `applicable` or `not_applicable` and a `reason`. These declarations
  describe coverage and do not affect test selection.
- `requiredDynamicConfig` - Optional server settings that the feature requires.
  This is inventory metadata. Set the values in the server configuration or use
  `runVariants[].dynamicConfig` to apply overrides on embedded servers.
- `go`
  - `minVersion` - Minimum version in Go this feature should be run in. The feature will be skipped in older versions.
- `runVariants` - Optional list of named ways to run the feature. If present, the runner executes the feature once per
  variant. Each variant gets a fresh embedded dev server, namespace, and task queue.
  - `name` - Required stable name for the variant. It is included in logs and summary output as
    `feature/path#variant-name`.
  - `dynamicConfig` - Optional map of Temporal dynamic config values to apply when starting the embedded dev server for
    this variant. These values override `dockerfiles/dynamicconfig/docker.yaml` for this variant only.
  - `expectNamespaceCapabilities` - Optional map of namespace capability field names to expected boolean values. The
    runner checks these with `DescribeNamespace` after the variant's server starts and before the feature runs. Keys
    must match `DescribeNamespace` capability field names. When set, the validated values are also available to the
    feature process as JSON in `FEATURE_NAMESPACE_CAPABILITIES` for variant-specific assertions.

For example:

```json
{
  "runVariants": [
    {
      "name": "feature-enabled",
      "dynamicConfig": {
        "frontend.someFeatureFlag": true
      },
      "expectNamespaceCapabilities": {
        "someFeatureCapability": true
      }
    },
    {
      "name": "feature-disabled",
      "dynamicConfig": {
        "frontend.someFeatureFlag": false
      },
      "expectNamespaceCapabilities": {
        "someFeatureCapability": false
      }
    }
  ]
}
```

Run variants require the runner to start the embedded dev server so it can apply each variant's dynamic config. They
cannot be used with `--server`, which points the runner at an already-running external server. When `--server` is used
without explicit feature patterns, the runner skips features with `runVariants`.

There are also files in the `history/` subdirectory which contain history files used during run. See the
"History Checking" and "Generating History" sections for more info.

### Writing snippets for documentation

The repo can also be used as a way to author buildable/testable example snippets for our documentation. This is done
using Snipsync as described in the 
[documentation repo](https://github.com/temporalio/documentation/blob/main/CONTRIBUTING.md#snipsync).

Snippets may be sourced from normal features, or, if writen purely for usage as a docs snippet they should be placed
in `features/snippets/snippet_name`. Beyond the path prefix, the folder contents should follow the same practices
as for a normal feature.

To define a snippet, use syntax like the following, where hellouniverse is the snippet identifier.

```
// @@@SNIPSTART hellouniverse
func HelloUniverse() {
	fmt.Println("Hello Universe!")
}
// @@@SNIPEND
```

### Best Practices

- Try to only demonstrate/test one feature per feature directory.
  - Code should be kept as short and clear as possible.
  - No need to over-assert on a bunch of values, just confirm that the feature does what is expected via its output.
- A Go feature should be in `feature.go`.
  - For incompatible versions, different files like `feature_pre1.11.0.go` can be present using build tags
- A Java feature should be in `feature.java`.
- A TypeScript feature should be in `feature.ts`.

  **NOTE**: TypeScript features include workflow and non workflow code in the same file. Those are run in different
  environments so they may not share variables and the feature author should keep the workflow runtime limitations in
  mind when writing features.

- A Python feature should be in `feature.py`.
- A Ruby feature should be in `feature.rb`.
- A Rust feature should be in `feature.rs`; see [Rust feature conventions](#rust-feature-conventions).
- Add a README.md to each feature directory.
  - README should have a title summarizing the feature (only first letter needs to be in title case), then a short
    paragraph explaining the feature and its purpose, and then optionally another paragraph explaining details of the
    specific code steps.
  - Other sections can also explain decisions made in language specific ways or other details about versions/approaches.
  - Feel free to add links and more text as necessary.
- Verification/regression feature directories for bugs should be under `features/bugs/<lang>`.
  - Ideally the checking of the result has a version condition that shows in earlier versions it should fail and in
    newer versions it should succeed.
- The more languages per non-bug feature, the better. Try not to create non-bug features that use specific language
  constructs unless that's the purpose of the feature.
- Refactor liberally to create shortcuts and better harnesses for making features easy to read and write.
  - This is not a library used by anyone, there are no backwards compatibility concerns. If one feature uses something
    that has value to another, extract and put in helper/harness and have both use it.
- History should be generated for each feature on the earliest version the feature is expected to work at without
  history changes.

### Rust feature conventions

Each `feature.rs` must export `pub fn feature() -> Box<dyn Feature>` using `crate::harness`;
Cargo registers these files automatically. See
[`signal/basic`](features/signal/basic/feature.rs) and
[`activity/basic_no_workflow_timeout`](features/activity/basic_no_workflow_timeout/feature.rs)
for worker setup, result assertions, and replay registration.

#### Generating History

To generate history, run the same test (see the "Running" section) for the version to generate at, but use the
`--generate-history` option. When generating history, only one test can be specified and the version of the SDK must be
specified. Any existing history for that feature, language, and version will be overwritten.

History generation should only be needed when first developing a feature or when a version intentionally introduces an
incompatibility. Otherwise, history files should remain checked in and not regenerated.

## Usage within CI

The repo defines GitHub workflows which are designed to allow running the SDK features suites
against changes to an SDK, or against changes to server. The former is accomplished by syncing the
SDK repo and using it as a path-version when running the suites. The latter is accomplished by
building the changes to server into a docker image, and using that docker image for the server
when running the suites.

Publishing docker images of the features runner/suites is also supported. It may be run
[manually](https://github.com/temporalio/features/actions/workflows/all-docker-images.yaml),
but is also triggered by default on each push to main.

The dynamic configuration file located at `dockerfiles/dynamicconfig/docker.yaml` defines the dynamic configuration
settings needed for features to run, and should be used as part of or all of the dynamic config settings for any
external server not using the basic docker-compose setup.

## TODO

- Add support for replaying testing of all versions _inside_ each SDKs harness as part of the run
- Add many more feature workflows
- Document how to use this framework to easily write and test features even when not committing
- Log swallowing and concurrent execution
- Investigate support for changing runtime versions (i.e. Go, Java, and Node versions)
- Investigate support for changing server versions
- CI support
  - Support using a commit hash and alternative git location for an SDK to run against
