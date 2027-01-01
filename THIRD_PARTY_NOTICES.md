# Third-party and inherited code notices

The root [MIT license](LICENSE) applies to original code in this repository.
The files and portions listed below retain their applicable upstream license
terms and copyright notices.

## Apache-2.0

The [Gradle 8.10.2 wrapper](https://github.com/gradle/gradle/tree/v8.10.2) is
distributed under the [Apache License, Version 2.0](LICENSES/Apache-2.0.txt):

- [`gradlew`](gradlew): Copyright © 2015-2021 the original authors.
- [`gradlew.bat`](gradlew.bat): Copyright 2015 the original author or authors.
- [`gradle/wrapper/gradle-wrapper.jar`](gradle/wrapper/gradle-wrapper.jar):
  Includes the license text at `META-INF/LICENSE`.

[`features/data_converter/codec/Base64Codec.java`](features/data_converter/codec/Base64Codec.java)
was adapted from [`encryptedpayloads/CryptCodec.java` in `temporalio/samples-java`](https://github.com/temporalio/samples-java/blob/3e55d09/core/src/main/java/io/temporal/samples/encryptedpayloads/CryptCodec.java)
under the [Apache License, Version 2.0](LICENSES/Apache-2.0.txt):

- Copyright (c) 2020 Temporal Technologies, Inc. All Rights Reserved
- Copyright 2012-2016 Amazon.com, Inc. or its affiliates. All Rights Reserved.
- Modifications copyright (C) 2017 Uber Technologies, Inc.

## BSD-3-Clause

[`harness/go/harness/httpproxy.go`](harness/go/harness/httpproxy.go)
was adapted from Go's [`TestTransportProxy` in `src/net/http/transport_test.go`](https://github.com/golang/go/blob/go1.22.2/src/net/http/transport_test.go#L1386)
under the [BSD-3-Clause license](LICENSES/BSD-3-Clause.txt).

- Copyright 2011 The Go Authors. All rights reserved. (upstream source)
- Copyright (c) 2009 The Go Authors. All rights reserved. (license text)

## MIT

The following portions of files retain the [MIT license](LICENSE) and their
upstream copyright notices:

- `buildCLIZapLogger` in [`harness/go/harness/log.go`](harness/go/harness/log.go)
  was copied from [`common/log/zap_logger.go` in `temporalio/temporal`](https://github.com/temporalio/temporal/blob/58af5da4d614/common/log/zap_logger.go#L213).
  - Copyright (c) 2020 Temporal Technologies Inc.  All rights reserved.
  - Copyright (c) 2020 Uber Technologies, Inc.
- [`features/data_converter/codec/feature.py`](features/data_converter/codec/feature.py)
  includes a codec adapted from [`encryption/codec.py` in `temporalio/samples-python`](https://github.com/temporalio/samples-python/blob/1a414e2d4f94f662a414cc8c3c0b9f2abd1ed251/encryption/codec.py).
  - Copyright (c) 2022 Temporal Technologies Inc.  All rights reserved.
- [`harness/python/util.py`](harness/python/util.py)
  includes utilities copied from [`tests/helpers/__init__.py` in `temporalio/sdk-python`](https://github.com/temporalio/sdk-python/blob/1d89d758b2cbef85ad1ec57938eb94ad90c6bb40/tests/helpers/__init__.py).
  - Copyright (c) 2022 Temporal Technologies Inc.  All rights reserved.
