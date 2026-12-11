# External storage S3 interoperability

Payloads larger than the external storage threshold are stored in S3 by the `aws.s3driver` driver, and the
workflow history contains only references to them. All SDKs must write the same references and objects, and
each SDK must read the references and objects that another SDK wrote.

The feature:

* Starts a workflow with a 2 KiB string. The external storage threshold is 1 KiB, so the client stores the
  input, and the worker stores the result.
* Checks that the client gets the input back as the result.
* Checks that the history contains references with the expected driver name, bucket, key and SHA-256 hash, and
  that each stored object decodes to the input. The PHP SDK also writes the
  `__temporal_external_storage_reference` marker, and the PHP feature checks it.
* Signals the workflow with each recorded reference in the `data` directory. The workflow fails if it does not
  read the input value from each of them. This checks that each SDK reads the references and objects that the
  other SDKs and their earlier versions wrote.
* Compares the reference and the object that the client wrote with the recorded data of the same SDK, so a
  change of the format fails the feature.

# Recorded data

Each file in the `data` directory holds the input reference and the stored object that one SDK version
wrote, as `<lang>.<version>.json`. The namespace in the reference is replaced with `namespace`. To record
the data of the current SDK version, run the feature with `TEMPORAL_FEATURES_S3_INTEROP_RECORD=1`.

# Storage

The Go and Java features give the S3 driver a client that writes the objects to files in a temporary
directory, so they need no S3 server.

The PHP worker runs in RoadRunner, and RoadRunner stores payloads only through its built-in S3 driver. For
PHP, the runner starts an in-memory S3 server and sets these environment variables. To use another S3
server, set them before the run:

* `TEMPORAL_FEATURES_S3_BUCKET` - the bucket. It must exist.
* `TEMPORAL_FEATURES_S3_ENDPOINT` - an optional S3-compatible endpoint, for example MinIO. Path-style
  addressing is used with it.
* `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_REGION` - the credentials and the region.

The PHP harness passes the bucket, the endpoint and the 1 KiB threshold to the `temporal.external_storage`
section of RoadRunner.
This section is available in RoadRunner 3.3.0 and later.
