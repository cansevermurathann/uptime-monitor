# Uptime Monitor

[![Go checks](https://github.com/cansevermurathann/uptime-monitor/actions/workflows/tests.yml/badge.svg)](https://github.com/cansevermurathann/uptime-monitor/actions/workflows/tests.yml)

A Go CLI that checks HTTP services once and returns a useful exit code for CI
and scheduled monitoring. Detect failures that a status-only check can miss:
a login page returning 200, an unhealthy JSON response, a slow endpoint, or an
expiring TLS certificate.

Built with the Go standard library. Runs on Linux and Windows; no database or
background service is required.

## Try it in two minutes

Download Linux/Windows amd64 packages from a successful
[workflow run](https://github.com/cansevermurathann/uptime-monitor/actions/workflows/tests.yml).
Artifacts include SHA-256 checksums and are retained for seven days; GitHub may
require sign-in. Go is not needed to run a downloaded binary. See
[download and verification instructions](docs/guide.md#download-a-verified-build).

Or build from source with Go 1.27.5 (minimum supported: 1.26.12):

```sh
git clone https://github.com/cansevermurathann/uptime-monitor.git
cd uptime-monitor
go build -o uptime-monitor .
```

On Windows, build with `go build -o uptime-monitor.exe .` and run
`.\uptime-monitor.exe`. For a local demo, start this in a second terminal:

```sh
python -m http.server 8000 --bind 127.0.0.1
```

Then check an available and a missing page:

```sh
./uptime-monitor -timeout 2s http://127.0.0.1:8000/ http://127.0.0.1:8000/missing
# First target: UP, status 200. Second: DOWN, status 404. Process exits 1.
```

Flags precede URLs. Paths, query values, and server responses in your own checks
can contain private data: query strings and fragments are removed from output;
URL paths remain visible.

## A realistic API health check

```sh
./uptime-monitor -json -timeout 2s -expect-content-type application/json \
  -expect-json '{"pointer":"/status","value":"healthy"}' https://example.com/health
```

Use this shape with your own endpoint. It requires a successful status, a JSON
media type (valid charset parameters are allowed), and a matching JSON field.
A 200 HTML login page becomes `MISMATCH` instead of a false success.

| Capability | Why it matters |
| --- | --- |
| Explicit environment/direct proxy routing | Choose the network path used to check internal services |
| `-validate-config` without service requests or snapshot writes | Catch configuration errors before running a deployment check |
| Bounded concurrency, per-request timeout, batch deadline | Check multiple services without unbounded work |
| Status, header, content-type, body and JSON assertions | Validate service behavior beyond a 200 response |
| Verified TLS, custom CA and mTLS, protocol and leaf/chain expiry policies | Check internal services without disabling trust checks |
| Indexed JSON/text and Prometheus output, atomic `.prom` snapshots | Correlate redacted targets and integrate with monitoring |
| Fixed failure reasons, error classification, first-response-byte timing and connection reuse | Interpret failures and latency without raw error leakage |
| Downloadable Docker image with checksum and a separate load test | Run the tested image without rebuilding or installing Go |
| Portable packages, checksums and native Windows artifact checks | Test the exact downloadable executable |

## Design and tradeoffs

The CLI validates the entire target inventory and configuration before starting
network checks. A bounded worker pool shares an invocation-owned transport;
results are collected in input order. Observation is separated from policy:
request results are evaluated for status, assertions, latency and certificate
expiry, then rendered as text, JSON or metrics.

Checks run once. There are no automatic application-level retries or uptime
history; a scheduler can run the CLI repeatedly. Redirect following is disabled
by default and can be enabled only within the same origin. Body assertions read
a bounded decoded response, with strict JSON validation. Header-only checks
close the body without unbounded draining. These choices keep failures visible
and resource use predictable. See the [full user guide](docs/guide.md) for exact
limits, precedence and platform behavior.

| Exit code | Meaning |
| --- | --- |
| `0` | All checks passed |
| `1` | A check failed or the batch deadline was exceeded |
| `2` | Invalid configuration or an output failure |
| `130` | Network phase canceled |

## Keep output formats independently testable

Human-readable rendering lives in `text_output.go`; observation and policy
remain outside presentation. JSON mode reuses one standard-library encoder for
the batch and skips text-only formatting. Golden-line tests lock down optional
metadata order, observed zero values, quoting and writer-error propagation.
The independent executable contract still exercises all delivered output modes.

Measure the current serializers without network requests:

```sh
go test -run '^

```sh
go test -race -timeout 60s ./...
go vet ./...
```

Tests use local HTTP/TLS servers, generated certificates, temporary files and
injected transports. The Windows race suite requires a C compiler. CI tests Go
1.26.12 and 1.27.5 on Linux and Windows, fuzzes JSON, target, request-header and status-set
parsers, validates Prometheus
rules and actual CLI metrics with promtool, scans source/binaries with govulncheck,
and runs the downloaded Windows
package after checksum and provenance verification. A green run describes that
commit's checks; a clean scan is not proof that no vulnerabilities exist.

The status-set fuzz target checks bounded input, fixed diagnostics, unique codes,
canonical round trips, equivalent duplicate/whitespace forms and independent
results between invocations. Run it locally without service requests:

```sh
go test -run '^$' -fuzz '^FuzzStatusExpectation$' -fuzztime 10s -parallel 2 -timeout 2m .
```

CI runs seven bounded fuzz targets for ten seconds each with two workers.
A failure is minimized and its regression corpus is retained for seven days.
The seed cases also run in the normal Linux/Windows race suites. This follows
[Go's native fuzzing guidance](https://go.dev/doc/security/fuzz/); a bounded
passing run does not prove that every possible input is correct.

Download the tested Linux amd64 image from the workflow’s separate container
artifact, or build with `docker build -t uptime-monitor .`. See
[container usage and validation](https://github.com/cansevermurathann/uptime-monitor/blob/main/docs/container.md) for network, mount and
provenance details.

## Check the executable you actually deliver

An independent Python standard-library harness exercises an existing binary
against loopback HTTP fixtures: GET/HEAD, zero/unknown Age, followed redirects,
no-store policy failures, private values and exit codes. It validates JSON/text,
selected Prometheus samples, atomic snapshot output and JUnit reports.

CI runs this contract on each compiled Linux/Windows matrix binary and again
on the **extracted native packages**. The downloaded Windows test does not
rebuild; both package checks verify the expected clean commit before service
requests. Seven negative-control tests check that the validator rejects altered
output. See [commands and scope](docs/guide.md#verify-a-delivered-executable-without-rebuilding).

## Verify native package reproducibility

The CI distribution artifact is rebuilt twice from the same committed revision.
Both local Git checkouts use different absolute paths (one contains spaces),
separate cold Go build/module caches and temporary directories. The second
checkout also has different tracked-file timestamps. The complete Linux TAR.GZ,
Windows ZIP and `SHA256SUMS` must match each other and the actual downloaded
distribution artifact byte-for-byte.

From a checkout with committed tracked changes, using Git, Python 3 and the
documented Go toolchain:

```sh
python3 -m unittest discover -s scripts -p 'test_reproducible_packages.py' -v
python3 scripts/check_reproducible_packages.py
# To also compare a downloaded native artifact:
python3 scripts/check_reproducible_packages.py --reference /path/to/unpacked-artifact
```

The verifier clones committed source locally; untracked files are not copied.
Package rebuilding uses `GOTOOLCHAIN=local`, `GOPROXY=off`, `GOENV=off`, fixed
distribution target settings and isolated caches. No dependency downloads are
required for this standard-library project. A mismatch fails CI. Negative
controls reject changed bytes even with identical sizes/timestamps, truncated
or appended data, missing/extra entries, directories and symlinks.

This checks native packages on a Linux CI host with Go 1.27.5. It does not claim
identical output across different compiler versions, every host environment,
or Docker image archives. The separate checksum and package execution checks
still validate integrity and behavior. The method follows the
[Reproducible Builds definition](https://reproducible-builds.org/docs/definition/).

## Enforce an age budget when your endpoint supplies Age

Use this opt-in policy for endpoints whose contract includes an Age field:

```sh
./uptime-monitor -max-response-age 30s -json https://example.com/health
```

A positive `-max-response-age` requires a **known, unambiguous, unsaturated**
final response Age no greater than the duration. Equality passes. Missing,
malformed, repeated or saturated values fail conservatively, rather than
pretending the response is fresh. Direct uncached endpoints commonly omit Age;
enable this policy only when you intend to require that metadata. The default
`0` disables the policy and preserves ordinary status/content checks. Negative
durations are configuration errors (exit 2) before requests or snapshot writes.

Age has whole-second precision. A 1.5s budget accepts Age 1 and rejects Age 2;
budgets below one second require Age 0. Integer division avoids floating-point
boundary errors and multiplication overflow. A saturated 2^31 value cannot prove
an upper bound and always fails, even with a very large configured budget.

The existing Age observation is unchanged. A violation adds the fixed
`response_age` failure reason and uses the existing `MISMATCH` state (exit 1).
Status, HTTP-version, response-header, body and JSON failures retain their
precedence; age policy precedes latency and certificate-expiry states. Multiple
observed failures are still reported. A request/body-read error reports only
`request`, without evaluating incomplete policies. Redirects use the final
response; intermediate Age values and trailers cannot satisfy the requirement.

Text/JSON report the same reason, Prometheus output and snapshots include
`uptime_monitor_check_failure{...,reason="response_age"} 1`, and JUnit records
a failed test case. `-validate-config` validates the setting without fetching
service metadata. No cache-busting headers, retries or extra requests are added.

This checks a sender's estimate from
[RFC 9111 section 5.1](https://www.rfc-editor.org/rfc/rfc9111.html#section-5.1).
It does not calculate HTTP cache freshness from Date/Expires/Cache-Control,
authenticate a cache's claims, or prove that the origin was contacted.

### Local age-budget demo

Use the loopback server from [the response-age demo](docs/guide.md#local-response-age-demo):

```sh
./uptime-monitor -proxy-mode direct -max-response-age 30s -json http://127.0.0.1:8000/aged
# Age 120: MISMATCH, failure_reasons ["response_age"], exit 1.
./uptime-monitor -proxy-mode direct -max-response-age 120s -json http://127.0.0.1:8000/aged
# Age 120 equals the limit: UP, exit 0.
./uptime-monitor -proxy-mode direct -max-response-age 30s -json http://127.0.0.1:8000/unknown
# Invalid Age: MISMATCH; no invented response_age_seconds value, exit 1.
```

Automated tests cover exact/subsecond boundaries, large integers, disabled
compatibility, strict unknown metadata, concurrent GET/HEAD checks, all output
modes, privacy, configuration without side effects, precedence, redirect scope
and request errors. The actual-CLI promtool contract also verifies age-policy
failure metrics on HTTP/1 and HTTP/2.

## Inspect cache age on health responses

Valid final-response `Age` metadata appears as `response_age_seconds` in JSON,
`response_age=Ns` in terminal output and a Prometheus gauge. This helps diagnose
cached health responses without exposing raw header values. Unknown age is
omitted; the observation does not decide freshness or change service verdicts.
See the [parsing rules and local demo](docs/guide.md#observe-the-server-reported-response-age).

## Diagnose redirect chains

JSON/text and Prometheus output report how many redirects were followed before
the final HTTP response. This makes unexpected redirect chains visible while
keeping intermediate destinations out of reports. For example:

```sh
./uptime-monitor -max-redirects 3 -json https://example.com/health
```

A direct response reports `redirect_count: 0`; a failed request omits the
observation. See the [counting rules and local demo](docs/guide.md#observe-followed-redirects-without-exposing-destinations).

## Verify health endpoint caching policy

```sh
./uptime-monitor -expect-no-store -json https://example.com/health
```

Require a valueless `no-store` directive in the final `Cache-Control` response
header without depending on directive order or casing. Quoted text containing
`no-store` cannot produce a false pass. Missing or malformed policy fails with
the existing `response_headers` reason. This checks the advertised directive,
not whether a cache actually obeys it or whether a response is fresh. See the
[parsing contract and local demo](docs/guide.md#require-a-no-store-response-directive).

## Accept selected health statuses

Allow a health endpoint to return either 200 or 204 while rejecting an unexpected
201 response:

```sh
./uptime-monitor -expect-status 200,204 -json -file targets.txt
```

A single code still works, and the default remains any 2xx. Other header, body,
latency and TLS checks still apply to accepted statuses. See
[status sets and a local demo](docs/guide.md#accept-selected-status-codes).

## Catch unwanted response headers

Check that a health endpoint does not issue a session cookie or expose a debug
header:

```sh
./uptime-monitor -expect-header-absent Set-Cookie -expect-header-absent X-Debug \
  -json http://localhost:8000/health
```

A present field fails even when its value is empty. Names are case-insensitive;
results use the existing `MISMATCH` state and `response_headers` failure reason.
See [header absence checks](docs/guide.md#require-response-headers-to-be-absent)
for supported fields, final-response scope and a local demo.

## TLS key exchange visibility

Verified HTTPS responses report the negotiated key exchange as
`tls_key_exchange` in JSON/text and `uptime_monitor_tls_key_exchange_info` in
Prometheus output. For example, this distinguishes `X25519MLKEM768` from a
classical group without guessing from the TLS version or cipher suite.
Production clients retain Go's default negotiation preferences. See
[TLS group observations and local verification](docs/guide.md#tls-key-exchange-observations).

## CI test reports

Write a JUnit XML report for service checks:

```sh
./uptime-monitor -junit -summary -file targets.txt > health-report.xml
```

Each configured target becomes a uniquely named test case. Failed status,
content, latency and certificate policies become test failures; the process still
exits nonzero. Summaries stay on stderr so stdout remains valid XML. See
[JUnit output and CI examples](docs/guide.md#junit-xml-for-ci) for report handling
and privacy details.

## Server cooldown hints

For final HTTP 429/503 responses, valid `Retry-After` hints appear as
`retry_after_seconds` in JSON, `retry_after=12s` in text, and
`uptime_monitor_retry_after_seconds` in Prometheus output and snapshots.
This helps operators diagnose rate limiting and temporary overload. Checks still
run once; the monitor never sleeps or retries automatically. See the
[parsing contract and local demo](docs/guide.md#server-cooldown-hints).

## Explore further

- [Full CLI user guide and examples](docs/guide.md)
- [Prometheus setup and alert examples](https://github.com/cansevermurathann/uptime-monitor/tree/main/monitoring)
- [Workflow results and downloadable packages](https://github.com/cansevermurathann/uptime-monitor/actions/workflows/tests.yml)
- [Source and tests](https://github.com/cansevermurathann/uptime-monitor)

Downloaded archives include this overview and `docs/guide.md`, so the complete
CLI documentation is available offline. Repository examples and external
reference links require a browser connection.
 -bench '^BenchmarkResultOutput

```sh
go test -race -timeout 60s ./...
go vet ./...
```

Tests use local HTTP/TLS servers, generated certificates, temporary files and
injected transports. The Windows race suite requires a C compiler. CI tests Go
1.26.12 and 1.27.5 on Linux and Windows, fuzzes JSON, target, request-header and status-set
parsers, validates Prometheus
rules and actual CLI metrics with promtool, scans source/binaries with govulncheck,
and runs the downloaded Windows
package after checksum and provenance verification. A green run describes that
commit's checks; a clean scan is not proof that no vulnerabilities exist.

The status-set fuzz target checks bounded input, fixed diagnostics, unique codes,
canonical round trips, equivalent duplicate/whitespace forms and independent
results between invocations. Run it locally without service requests:

```sh
go test -run '^$' -fuzz '^FuzzStatusExpectation$' -fuzztime 10s -parallel 2 -timeout 2m .
```

CI runs seven bounded fuzz targets for ten seconds each with two workers.
A failure is minimized and its regression corpus is retained for seven days.
The seed cases also run in the normal Linux/Windows race suites. This follows
[Go's native fuzzing guidance](https://go.dev/doc/security/fuzz/); a bounded
passing run does not prove that every possible input is correct.

Download the tested Linux amd64 image from the workflow’s separate container
artifact, or build with `docker build -t uptime-monitor .`. See
[container usage and validation](https://github.com/cansevermurathann/uptime-monitor/blob/main/docs/container.md) for network, mount and
provenance details.

## Check the executable you actually deliver

An independent Python standard-library harness exercises an existing binary
against loopback HTTP fixtures: GET/HEAD, zero/unknown Age, followed redirects,
no-store policy failures, private values and exit codes. It validates JSON/text,
selected Prometheus samples, atomic snapshot output and JUnit reports.

CI runs this contract on each compiled Linux/Windows matrix binary and again
on the **extracted native packages**. The downloaded Windows test does not
rebuild; both package checks verify the expected clean commit before service
requests. Seven negative-control tests check that the validator rejects altered
output. See [commands and scope](docs/guide.md#verify-a-delivered-executable-without-rebuilding).

## Verify native package reproducibility

The CI distribution artifact is rebuilt twice from the same committed revision.
Both local Git checkouts use different absolute paths (one contains spaces),
separate cold Go build/module caches and temporary directories. The second
checkout also has different tracked-file timestamps. The complete Linux TAR.GZ,
Windows ZIP and `SHA256SUMS` must match each other and the actual downloaded
distribution artifact byte-for-byte.

From a checkout with committed tracked changes, using Git, Python 3 and the
documented Go toolchain:

```sh
python3 -m unittest discover -s scripts -p 'test_reproducible_packages.py' -v
python3 scripts/check_reproducible_packages.py
# To also compare a downloaded native artifact:
python3 scripts/check_reproducible_packages.py --reference /path/to/unpacked-artifact
```

The verifier clones committed source locally; untracked files are not copied.
Package rebuilding uses `GOTOOLCHAIN=local`, `GOPROXY=off`, `GOENV=off`, fixed
distribution target settings and isolated caches. No dependency downloads are
required for this standard-library project. A mismatch fails CI. Negative
controls reject changed bytes even with identical sizes/timestamps, truncated
or appended data, missing/extra entries, directories and symlinks.

This checks native packages on a Linux CI host with Go 1.27.5. It does not claim
identical output across different compiler versions, every host environment,
or Docker image archives. The separate checksum and package execution checks
still validate integrity and behavior. The method follows the
[Reproducible Builds definition](https://reproducible-builds.org/docs/definition/).

## Enforce an age budget when your endpoint supplies Age

Use this opt-in policy for endpoints whose contract includes an Age field:

```sh
./uptime-monitor -max-response-age 30s -json https://example.com/health
```

A positive `-max-response-age` requires a **known, unambiguous, unsaturated**
final response Age no greater than the duration. Equality passes. Missing,
malformed, repeated or saturated values fail conservatively, rather than
pretending the response is fresh. Direct uncached endpoints commonly omit Age;
enable this policy only when you intend to require that metadata. The default
`0` disables the policy and preserves ordinary status/content checks. Negative
durations are configuration errors (exit 2) before requests or snapshot writes.

Age has whole-second precision. A 1.5s budget accepts Age 1 and rejects Age 2;
budgets below one second require Age 0. Integer division avoids floating-point
boundary errors and multiplication overflow. A saturated 2^31 value cannot prove
an upper bound and always fails, even with a very large configured budget.

The existing Age observation is unchanged. A violation adds the fixed
`response_age` failure reason and uses the existing `MISMATCH` state (exit 1).
Status, HTTP-version, response-header, body and JSON failures retain their
precedence; age policy precedes latency and certificate-expiry states. Multiple
observed failures are still reported. A request/body-read error reports only
`request`, without evaluating incomplete policies. Redirects use the final
response; intermediate Age values and trailers cannot satisfy the requirement.

Text/JSON report the same reason, Prometheus output and snapshots include
`uptime_monitor_check_failure{...,reason="response_age"} 1`, and JUnit records
a failed test case. `-validate-config` validates the setting without fetching
service metadata. No cache-busting headers, retries or extra requests are added.

This checks a sender's estimate from
[RFC 9111 section 5.1](https://www.rfc-editor.org/rfc/rfc9111.html#section-5.1).
It does not calculate HTTP cache freshness from Date/Expires/Cache-Control,
authenticate a cache's claims, or prove that the origin was contacted.

### Local age-budget demo

Use the loopback server from [the response-age demo](docs/guide.md#local-response-age-demo):

```sh
./uptime-monitor -proxy-mode direct -max-response-age 30s -json http://127.0.0.1:8000/aged
# Age 120: MISMATCH, failure_reasons ["response_age"], exit 1.
./uptime-monitor -proxy-mode direct -max-response-age 120s -json http://127.0.0.1:8000/aged
# Age 120 equals the limit: UP, exit 0.
./uptime-monitor -proxy-mode direct -max-response-age 30s -json http://127.0.0.1:8000/unknown
# Invalid Age: MISMATCH; no invented response_age_seconds value, exit 1.
```

Automated tests cover exact/subsecond boundaries, large integers, disabled
compatibility, strict unknown metadata, concurrent GET/HEAD checks, all output
modes, privacy, configuration without side effects, precedence, redirect scope
and request errors. The actual-CLI promtool contract also verifies age-policy
failure metrics on HTTP/1 and HTTP/2.

## Inspect cache age on health responses

Valid final-response `Age` metadata appears as `response_age_seconds` in JSON,
`response_age=Ns` in terminal output and a Prometheus gauge. This helps diagnose
cached health responses without exposing raw header values. Unknown age is
omitted; the observation does not decide freshness or change service verdicts.
See the [parsing rules and local demo](docs/guide.md#observe-the-server-reported-response-age).

## Diagnose redirect chains

JSON/text and Prometheus output report how many redirects were followed before
the final HTTP response. This makes unexpected redirect chains visible while
keeping intermediate destinations out of reports. For example:

```sh
./uptime-monitor -max-redirects 3 -json https://example.com/health
```

A direct response reports `redirect_count: 0`; a failed request omits the
observation. See the [counting rules and local demo](docs/guide.md#observe-followed-redirects-without-exposing-destinations).

## Verify health endpoint caching policy

```sh
./uptime-monitor -expect-no-store -json https://example.com/health
```

Require a valueless `no-store` directive in the final `Cache-Control` response
header without depending on directive order or casing. Quoted text containing
`no-store` cannot produce a false pass. Missing or malformed policy fails with
the existing `response_headers` reason. This checks the advertised directive,
not whether a cache actually obeys it or whether a response is fresh. See the
[parsing contract and local demo](docs/guide.md#require-a-no-store-response-directive).

## Accept selected health statuses

Allow a health endpoint to return either 200 or 204 while rejecting an unexpected
201 response:

```sh
./uptime-monitor -expect-status 200,204 -json -file targets.txt
```

A single code still works, and the default remains any 2xx. Other header, body,
latency and TLS checks still apply to accepted statuses. See
[status sets and a local demo](docs/guide.md#accept-selected-status-codes).

## Catch unwanted response headers

Check that a health endpoint does not issue a session cookie or expose a debug
header:

```sh
./uptime-monitor -expect-header-absent Set-Cookie -expect-header-absent X-Debug \
  -json http://localhost:8000/health
```

A present field fails even when its value is empty. Names are case-insensitive;
results use the existing `MISMATCH` state and `response_headers` failure reason.
See [header absence checks](docs/guide.md#require-response-headers-to-be-absent)
for supported fields, final-response scope and a local demo.

## TLS key exchange visibility

Verified HTTPS responses report the negotiated key exchange as
`tls_key_exchange` in JSON/text and `uptime_monitor_tls_key_exchange_info` in
Prometheus output. For example, this distinguishes `X25519MLKEM768` from a
classical group without guessing from the TLS version or cipher suite.
Production clients retain Go's default negotiation preferences. See
[TLS group observations and local verification](docs/guide.md#tls-key-exchange-observations).

## CI test reports

Write a JUnit XML report for service checks:

```sh
./uptime-monitor -junit -summary -file targets.txt > health-report.xml
```

Each configured target becomes a uniquely named test case. Failed status,
content, latency and certificate policies become test failures; the process still
exits nonzero. Summaries stay on stderr so stdout remains valid XML. See
[JUnit output and CI examples](docs/guide.md#junit-xml-for-ci) for report handling
and privacy details.

## Server cooldown hints

For final HTTP 429/503 responses, valid `Retry-After` hints appear as
`retry_after_seconds` in JSON, `retry_after=12s` in text, and
`uptime_monitor_retry_after_seconds` in Prometheus output and snapshots.
This helps operators diagnose rate limiting and temporary overload. Checks still
run once; the monitor never sleeps or retries automatically. See the
[parsing contract and local demo](docs/guide.md#server-cooldown-hints).

## Explore further

- [Full CLI user guide and examples](docs/guide.md)
- [Prometheus setup and alert examples](https://github.com/cansevermurathann/uptime-monitor/tree/main/monitoring)
- [Workflow results and downloadable packages](https://github.com/cansevermurathann/uptime-monitor/actions/workflows/tests.yml)
- [Source and tests](https://github.com/cansevermurathann/uptime-monitor)

Downloaded archives include this overview and `docs/guide.md`, so the complete
CLI documentation is available offline. Repository examples and external
reference links require a browser connection.
 -benchmem .
```

CI records a bounded 1000-iteration sample on Go 1.27.5/Linux. These benchmarks
report current time/allocation cost, not a historical before/after speedup or
end-to-end monitoring throughput. JSON continues to use the default
[`encoding/json.Encoder`](https://pkg.go.dev/encoding/json#Encoder) newline and
escaping behavior.

## Verify the project

```sh
go test -race -timeout 60s ./...
go vet ./...
```

Tests use local HTTP/TLS servers, generated certificates, temporary files and
injected transports. The Windows race suite requires a C compiler. CI tests Go
1.26.12 and 1.27.5 on Linux and Windows, fuzzes JSON, target, request-header and status-set
parsers, validates Prometheus
rules and actual CLI metrics with promtool, scans source/binaries with govulncheck,
and runs the downloaded Windows
package after checksum and provenance verification. A green run describes that
commit's checks; a clean scan is not proof that no vulnerabilities exist.

The status-set fuzz target checks bounded input, fixed diagnostics, unique codes,
canonical round trips, equivalent duplicate/whitespace forms and independent
results between invocations. Run it locally without service requests:

```sh
go test -run '^$' -fuzz '^FuzzStatusExpectation$' -fuzztime 10s -parallel 2 -timeout 2m .
```

CI runs seven bounded fuzz targets for ten seconds each with two workers.
A failure is minimized and its regression corpus is retained for seven days.
The seed cases also run in the normal Linux/Windows race suites. This follows
[Go's native fuzzing guidance](https://go.dev/doc/security/fuzz/); a bounded
passing run does not prove that every possible input is correct.

Download the tested Linux amd64 image from the workflow’s separate container
artifact, or build with `docker build -t uptime-monitor .`. See
[container usage and validation](https://github.com/cansevermurathann/uptime-monitor/blob/main/docs/container.md) for network, mount and
provenance details.

## Check the executable you actually deliver

An independent Python standard-library harness exercises an existing binary
against loopback HTTP fixtures: GET/HEAD, zero/unknown Age, followed redirects,
no-store policy failures, private values and exit codes. It validates JSON/text,
selected Prometheus samples, atomic snapshot output and JUnit reports.

CI runs this contract on each compiled Linux/Windows matrix binary and again
on the **extracted native packages**. The downloaded Windows test does not
rebuild; both package checks verify the expected clean commit before service
requests. Seven negative-control tests check that the validator rejects altered
output. See [commands and scope](docs/guide.md#verify-a-delivered-executable-without-rebuilding).

## Verify native package reproducibility

The CI distribution artifact is rebuilt twice from the same committed revision.
Both local Git checkouts use different absolute paths (one contains spaces),
separate cold Go build/module caches and temporary directories. The second
checkout also has different tracked-file timestamps. The complete Linux TAR.GZ,
Windows ZIP and `SHA256SUMS` must match each other and the actual downloaded
distribution artifact byte-for-byte.

From a checkout with committed tracked changes, using Git, Python 3 and the
documented Go toolchain:

```sh
python3 -m unittest discover -s scripts -p 'test_reproducible_packages.py' -v
python3 scripts/check_reproducible_packages.py
# To also compare a downloaded native artifact:
python3 scripts/check_reproducible_packages.py --reference /path/to/unpacked-artifact
```

The verifier clones committed source locally; untracked files are not copied.
Package rebuilding uses `GOTOOLCHAIN=local`, `GOPROXY=off`, `GOENV=off`, fixed
distribution target settings and isolated caches. No dependency downloads are
required for this standard-library project. A mismatch fails CI. Negative
controls reject changed bytes even with identical sizes/timestamps, truncated
or appended data, missing/extra entries, directories and symlinks.

This checks native packages on a Linux CI host with Go 1.27.5. It does not claim
identical output across different compiler versions, every host environment,
or Docker image archives. The separate checksum and package execution checks
still validate integrity and behavior. The method follows the
[Reproducible Builds definition](https://reproducible-builds.org/docs/definition/).

## Enforce an age budget when your endpoint supplies Age

Use this opt-in policy for endpoints whose contract includes an Age field:

```sh
./uptime-monitor -max-response-age 30s -json https://example.com/health
```

A positive `-max-response-age` requires a **known, unambiguous, unsaturated**
final response Age no greater than the duration. Equality passes. Missing,
malformed, repeated or saturated values fail conservatively, rather than
pretending the response is fresh. Direct uncached endpoints commonly omit Age;
enable this policy only when you intend to require that metadata. The default
`0` disables the policy and preserves ordinary status/content checks. Negative
durations are configuration errors (exit 2) before requests or snapshot writes.

Age has whole-second precision. A 1.5s budget accepts Age 1 and rejects Age 2;
budgets below one second require Age 0. Integer division avoids floating-point
boundary errors and multiplication overflow. A saturated 2^31 value cannot prove
an upper bound and always fails, even with a very large configured budget.

The existing Age observation is unchanged. A violation adds the fixed
`response_age` failure reason and uses the existing `MISMATCH` state (exit 1).
Status, HTTP-version, response-header, body and JSON failures retain their
precedence; age policy precedes latency and certificate-expiry states. Multiple
observed failures are still reported. A request/body-read error reports only
`request`, without evaluating incomplete policies. Redirects use the final
response; intermediate Age values and trailers cannot satisfy the requirement.

Text/JSON report the same reason, Prometheus output and snapshots include
`uptime_monitor_check_failure{...,reason="response_age"} 1`, and JUnit records
a failed test case. `-validate-config` validates the setting without fetching
service metadata. No cache-busting headers, retries or extra requests are added.

This checks a sender's estimate from
[RFC 9111 section 5.1](https://www.rfc-editor.org/rfc/rfc9111.html#section-5.1).
It does not calculate HTTP cache freshness from Date/Expires/Cache-Control,
authenticate a cache's claims, or prove that the origin was contacted.

### Local age-budget demo

Use the loopback server from [the response-age demo](docs/guide.md#local-response-age-demo):

```sh
./uptime-monitor -proxy-mode direct -max-response-age 30s -json http://127.0.0.1:8000/aged
# Age 120: MISMATCH, failure_reasons ["response_age"], exit 1.
./uptime-monitor -proxy-mode direct -max-response-age 120s -json http://127.0.0.1:8000/aged
# Age 120 equals the limit: UP, exit 0.
./uptime-monitor -proxy-mode direct -max-response-age 30s -json http://127.0.0.1:8000/unknown
# Invalid Age: MISMATCH; no invented response_age_seconds value, exit 1.
```

Automated tests cover exact/subsecond boundaries, large integers, disabled
compatibility, strict unknown metadata, concurrent GET/HEAD checks, all output
modes, privacy, configuration without side effects, precedence, redirect scope
and request errors. The actual-CLI promtool contract also verifies age-policy
failure metrics on HTTP/1 and HTTP/2.

## Inspect cache age on health responses

Valid final-response `Age` metadata appears as `response_age_seconds` in JSON,
`response_age=Ns` in terminal output and a Prometheus gauge. This helps diagnose
cached health responses without exposing raw header values. Unknown age is
omitted; the observation does not decide freshness or change service verdicts.
See the [parsing rules and local demo](docs/guide.md#observe-the-server-reported-response-age).

## Diagnose redirect chains

JSON/text and Prometheus output report how many redirects were followed before
the final HTTP response. This makes unexpected redirect chains visible while
keeping intermediate destinations out of reports. For example:

```sh
./uptime-monitor -max-redirects 3 -json https://example.com/health
```

A direct response reports `redirect_count: 0`; a failed request omits the
observation. See the [counting rules and local demo](docs/guide.md#observe-followed-redirects-without-exposing-destinations).

## Verify health endpoint caching policy

```sh
./uptime-monitor -expect-no-store -json https://example.com/health
```

Require a valueless `no-store` directive in the final `Cache-Control` response
header without depending on directive order or casing. Quoted text containing
`no-store` cannot produce a false pass. Missing or malformed policy fails with
the existing `response_headers` reason. This checks the advertised directive,
not whether a cache actually obeys it or whether a response is fresh. See the
[parsing contract and local demo](docs/guide.md#require-a-no-store-response-directive).

## Accept selected health statuses

Allow a health endpoint to return either 200 or 204 while rejecting an unexpected
201 response:

```sh
./uptime-monitor -expect-status 200,204 -json -file targets.txt
```

A single code still works, and the default remains any 2xx. Other header, body,
latency and TLS checks still apply to accepted statuses. See
[status sets and a local demo](docs/guide.md#accept-selected-status-codes).

## Catch unwanted response headers

Check that a health endpoint does not issue a session cookie or expose a debug
header:

```sh
./uptime-monitor -expect-header-absent Set-Cookie -expect-header-absent X-Debug \
  -json http://localhost:8000/health
```

A present field fails even when its value is empty. Names are case-insensitive;
results use the existing `MISMATCH` state and `response_headers` failure reason.
See [header absence checks](docs/guide.md#require-response-headers-to-be-absent)
for supported fields, final-response scope and a local demo.

## TLS key exchange visibility

Verified HTTPS responses report the negotiated key exchange as
`tls_key_exchange` in JSON/text and `uptime_monitor_tls_key_exchange_info` in
Prometheus output. For example, this distinguishes `X25519MLKEM768` from a
classical group without guessing from the TLS version or cipher suite.
Production clients retain Go's default negotiation preferences. See
[TLS group observations and local verification](docs/guide.md#tls-key-exchange-observations).

## CI test reports

Write a JUnit XML report for service checks:

```sh
./uptime-monitor -junit -summary -file targets.txt > health-report.xml
```

Each configured target becomes a uniquely named test case. Failed status,
content, latency and certificate policies become test failures; the process still
exits nonzero. Summaries stay on stderr so stdout remains valid XML. See
[JUnit output and CI examples](docs/guide.md#junit-xml-for-ci) for report handling
and privacy details.

## Server cooldown hints

For final HTTP 429/503 responses, valid `Retry-After` hints appear as
`retry_after_seconds` in JSON, `retry_after=12s` in text, and
`uptime_monitor_retry_after_seconds` in Prometheus output and snapshots.
This helps operators diagnose rate limiting and temporary overload. Checks still
run once; the monitor never sleeps or retries automatically. See the
[parsing contract and local demo](docs/guide.md#server-cooldown-hints).

## Explore further

- [Full CLI user guide and examples](docs/guide.md)
- [Prometheus setup and alert examples](https://github.com/cansevermurathann/uptime-monitor/tree/main/monitoring)
- [Workflow results and downloadable packages](https://github.com/cansevermurathann/uptime-monitor/actions/workflows/tests.yml)
- [Source and tests](https://github.com/cansevermurathann/uptime-monitor)

Downloaded archives include this overview and `docs/guide.md`, so the complete
CLI documentation is available offline. Repository examples and external
reference links require a browser connection.
