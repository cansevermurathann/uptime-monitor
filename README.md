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

## Check the type of changing JSON fields

A build ID or uptime counter changes on every deployment or request. Require its
JSON type without hard-coding its value:

```sh
./uptime-monitor -json -expect-json-type '{"pointer":"/uptime_seconds","type":"number"}' -expect-json-type '{"pointer":"/build/id","type":"string"}' https://example.com/health
```

The repeatable `-expect-json-type` option takes exactly a string `pointer` and a
string `type`. Supported case-sensitive types are `object`, `array`, `string`,
`number`, `boolean` and `null`. A missing selector fails even for type `null`;
an existing null matches only `null`. No coercion is performed: `"123"` is a
string, `false` is a boolean, and `1`, `1.0` and exponent forms are numbers.
Numbers are classified without converting them to floating point.

An empty pointer selects the root. Escaped keys and strict array indices follow
the same [JSON Pointer rules](https://www.rfc-editor.org/rfc/rfc6901.html) as
exact-value and presence assertions. All three assertion forms use AND and share
one strict document decode and the existing 64 KiB body limit. Type-only checks
use the same bounded reader, `json_matches`, `json_body_too_large`, `json` failure
reason and all five output modes. A missing/wrong type or malformed response
fails with exit 1; status and request failures keep their existing precedence.
Selectors, requested types and response values are not echoed in reports.

Malformed configuration, unknown types, HEAD requests and incompatible types
or exact values at an identical decoded pointer fail with exit 2 before network
requests or snapshot staging. Compatible duplicates, presence checks and exact
values are allowed. `-validate-config` performs the same checks without contacting
services. Cross-pointer parent/child relationships are not inferred.

For a local demo, serve this `health.json` using the quick-start Python server:

```json
{"status":"healthy","uptime_seconds":42.5,"build":{"id":"local-demo"}}
```

```sh
./uptime-monitor -expect-json-type '{"pointer":"/uptime_seconds","type":"number"}' http://127.0.0.1:8000/health.json
# UP, exit 0. Change 42.5 to "42.5" to get MISMATCH, exit 1.
```

This is a small JSON type contract, not a schema validator: `number` does not
require an integer or a range, and container types do not constrain their
contents. Types follow [RFC 8259](https://www.rfc-editor.org/rfc/rfc8259.html).
The implementation stays compatible with both supported Go versions and adds
no dependencies. Tests cover every type pairing, selector edge cases, strict
documents, preflight privacy, concurrent targets and the delivered binaries.

## Reject contradictory JSON checks before contacting services

Two exact `-expect-json` assertions cannot both pass when they select the same
field but require different values. The CLI now rejects that configuration with
exit 2 before requests, output records or snapshot staging:

```sh
./uptime-monitor -expect-json '{"pointer":"/status","value":"healthy"}' -expect-json '{"pointer":"/status","value":"unhealthy"}' https://example.com/health
# stderr: expect-json has conflicting values for the same JSON Pointer
# Empty stdout, exit 2, no service request.
```

Equivalent decoded pointer tokens are compared, including JSON Unicode escapes.
Token boundaries are retained for keys containing slashes, empty names, colons
or NUL characters. Values use the **existing strict equality contract**:
JSON types differ, array order matters, object member order does not, and number
spellings such as `1` and `1.0` remain distinct.

Identical repeated assertions are still valid. Presence checks may coexist with
exact value checks on the same pointer, including a required `null` value.
`-validate-config` performs the same conflict validation without contacting a
service or changing an existing snapshot. Diagnostics do not echo selectors or
expected values.

Value and type conflict validation detects only contradictions at identical decoded pointers. It does not
attempt to infer conflicts between parent/child selectors or other policies.
Normal response evaluation and exit codes are unchanged for valid configurations.
Tests cover conflicting primitives/objects, duplicate equivalents, null values,
pointer identity, no requests, snapshot preservation and the delivered binaries.

## Require a JSON field without fixing its value

Use `-expect-json-exists` when a health response must include a field whose value
changes, such as a build identifier or uptime counter:

```sh
./uptime-monitor -json -expect-json-exists /build/id -expect-json-exists /uptime_seconds https://example.com/health
# Combine presence with a fixed readiness value:
./uptime-monitor -expect-json '{"pointer":"/status","value":"healthy"}' -expect-json-exists /build/id https://example.com/health
```

The repeatable option takes a string-form JSON Pointer, using the same `~0`,
`~1`, object-key and strict array-index rules as `-expect-json`. An empty pointer
selects the document root. A field with value `null`, `false`, zero or an empty
string **is present**; a missing member or array entry fails. Presence does not
assert a value's type, non-emptiness or truthiness. Keep using `-expect-json`
for exact value checks.

Both assertion forms are combined with AND, share one strict decoded document
and use the existing 64 KiB decoded-body bound. Only GET is supported. Duplicate
members, malformed JSON, oversized bodies or missing selectors fail through
the existing `json_matches`, `MISMATCH`, `json` failure reason and exit 1.
The existing `json_body_too_large` diagnostic also applies to presence-only
checks. Status/request failures retain their precedence.

Invalid pointers, invalid UTF-8, inputs over 64 KiB and HEAD combinations are
configuration errors (exit 2) before HTTP requests or snapshot staging.
Pointers and response values are not echoed in output. `-validate-config`
validates the option without checking services. No extra requests, parsing
passes, body reads or dependencies are added.

For a local demo, put `{"status":"healthy","build":{"id":"local-demo"}}` in
`health.json`, start the quick-start Python server, and run:

```sh
./uptime-monitor -expect-json-exists /build/id http://127.0.0.1:8000/health.json
# UP, exit 0.
./uptime-monitor -expect-json-exists /missing http://127.0.0.1:8000/health.json
# MISMATCH, failure_reasons=json, exit 1.
```

## Fuzz cache directives without trusting substrings

The no-store assertion now has a dedicated coverage-guided fuzz target.
Arbitrary repeated Cache-Control fields are checked for input immutability,
field-name case folding, field-order independence, isolation between responses,
and rejection of malformed later fields. Invalid quoted strings are kept in
separate fields so a later field cannot repair an earlier unterminated quote.

A separate grammar generator wraps arbitrary bytes in a valid quoted extension
argument. It checks that embedded commas and the text `no-store` cannot
impersonate a directive, that a real valueless directive still passes alongside
valid extensions, and that arguments or malformed trailing syntax fail.
This provides expected verdicts independently of the production parser.

```sh
go test -run '^$' -fuzz '^FuzzCacheControlNoStore$' -fuzztime 10s -parallel 2 -timeout 2m .
```

Each input field is bounded to 4096 bytes for this CI exercise. Fourteen seed
pairs cover quoting, escaped quotes/backslashes, comma lists, whitespace,
repeated fields, forbidden controls and arbitrary high bytes. Seeds also run in
the ordinary Linux/Windows race suites. CI runs all eight fuzz targets for ten
seconds each with two workers and retains minimized failures for seven days.
This is a bounded regression search, not proof that every possible input is
correct. The existing assertion and CLI behavior are unchanged.

The properties follow
[HTTP quoted-string syntax](https://www.rfc-editor.org/rfc/rfc9110.html#section-5.6.4),
[no-store semantics](https://www.rfc-editor.org/rfc/rfc9111.html#section-5.2.2.5)
and [Go's native fuzzing guidance](https://go.dev/doc/security/fuzz/).

## Diagnose oversized JSON health responses

A failed JSON assertion can mean an incorrect field, malformed JSON or a
document that exceeds the bounded reader. When `-expect-json` completes its body
read, JSON/text output now includes `json_body_too_large`. It is `true` when the
decoded body exceeds **64 KiB**, and `false` when the bounded read finishes
without crossing that limit. A false value does not certify valid JSON or a
matching assertion; inspect `json_matches` and the existing verdict too.

```sh
./uptime-monitor -json -expect-json '{"pointer":"/status","value":"healthy"}' https://example.com/health
# An oversized document reports:
# state: MISMATCH, json_matches: false, json_body_too_large: true
# failure_reasons: ["json"], exit 1
```

The observation is omitted for status/header-only checks, substring-only checks,
and request/body-read errors. Unknown is never converted into false. An exact
64 KiB document remains eligible for JSON assertions. The limit counts decoded
bytes, including whitespace, rather than characters or compressed wire size.
Gzip responses therefore use the same limit.

This reuses the existing maximum 65537-byte JSON read: no extra reads, requests,
raw body output or retries are added. Assertion behavior, failure reasons and
state precedence remain unchanged. A compact dedicated health document is
preferable to a large general-purpose API response.

Prometheus stdout and snapshots expose the optional gauge
`uptime_monitor_json_body_too_large{target="...",check_index="..."}` as 0/1.
JUnit failure detail includes the same fixed boolean when observed; successful
test cases keep the existing common JUnit shape. Tests cover the exact boundary,
overflow, gzip, malformed documents, no-observation cases, privacy and all
output modes.

## Probe the HTTP/1 route explicitly

An HTTP/2-capable endpoint can behave differently through its HTTP/1 path.
Choose the client negotiation mode independently from the response assertion:

```sh
./uptime-monitor -http-mode http1 -expect-http-version 1.1 -json https://example.com/health
# Compare with ordinary negotiation:
./uptime-monitor -http-mode auto -json https://example.com/health
```

`-http-mode http1` enables only HTTP/1 on this invocation's standard-library
transport. HTTPS still verifies certificates, supports custom CA/mTLS and
honors the minimum TLS policy. It sends HTTP/1.1 requests; an HTTP/1.0 response
can still be observed, so use `-expect-http-version 1.1` if that exact response
version is required. The default `auto` preserves existing negotiation, including
HTTP/2 on compatible HTTPS servers. Neither mode enables cleartext HTTP/2.

The mode applies to GET/HEAD, concurrent checks and permitted redirects.
`http_version` and existing text/Prometheus/JUnit reports describe the **observed
final response**, rather than echoing the requested mode. No extra probes or
application retries are added. Proxy routing remains independent; when a proxy
terminates TLS, this controls the client-facing connection, not an unseen
proxy-to-origin hop.

Unknown modes and the contradictory combination `-http-mode http1
-expect-http-version 2.0` are configuration errors (exit 2), before network
checks or snapshot staging. `-validate-config` accepts compatible settings
without making requests. Modes are case-sensitive.

For a local plain HTTP demo, start the Python server from the quick start and
run:

```sh
./uptime-monitor -http-mode http1 -expect-http-version 1.0 -method HEAD http://127.0.0.1:8000/
```

Python's default simple server responds HTTP/1.0. The automatic tests use a local
HTTP/2-enabled TLS server to verify actual HTTP/2 versus HTTP/1.1 negotiation,
GET/HEAD, concurrency, redirect scope, all output modes, trust rejection and
isolation between consecutive invocations. The implementation uses
[Go's transport protocol set](https://pkg.go.dev/net/http#Transport.Protocols).

## Locate invalid targets without exposing their values

Target validation errors identify the first failing entry by its one-based
combined inventory index, using the same ordering as successful `check_index`
reports. For example:

```sh
./uptime-monitor -validate-config https://example.com/health 'https://example.com:0/health?token=secret'
# stderr: target 2: each target must have a valid host and a port from 1 to 65535; IPv6 literals require brackets
# stdout is empty; exit 2; no HTTP requests are sent.
```

The prefix applies to URL/credential validation, invalid host/port, HTTPS-only
policy and request-header origin mismatches. It never echoes a target, origin,
query, credential or header value. If `-file` is used, its nonblank, noncomment
entries come first, followed by positional URL arguments. A BOM and CRLF do
not consume extra entries. The index is an **entry number**, not a physical
file line number. Earlier file-read, count and flag errors keep their existing
diagnostics because no individual target has been selected at that stage.

The entire batch is still rejected before network requests or snapshot staging.
The same diagnostics apply during normal execution and `-validate-config`.
Tests verify exact indices across arguments, files, stdin and combined sources,
private-value redaction, first-error precedence and snapshot preservation.

## Bound target inventory input

Files and standard input supplied with `-file` are limited to **8 MiB total**,
including blank/comment lines, UTF-8 BOM and line endings. This prevents a
comment-heavy inventory from bypassing the existing target-count bound.
An exact-size inventory is accepted; overflow is a configuration error (exit 2)
before HTTP requests or snapshot writes. At most one extra byte is read to
detect overflow. The existing scanner line limit and target-count limit still
apply. Positional URL arguments do not consume this file-input budget.

Split larger inventories into separate invocations. An open pipe must still
reach EOF or provide the overflow byte; the request timeout/deadline does not
bound configuration input waiting. Tests cover boundary sizes, bounded reads,
reader failures and preservation of an existing snapshot on rejection.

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
go test -run '^$' -bench '^BenchmarkResultOutput$' -benchmem .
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
injected transports. The Windows race suite requires a C compiler. CI allows three minutes for the
complete Windows test package and 60 seconds on Linux; individual CLI request
and deadline tests retain their own bounds. CI tests Go
1.26.12 and 1.27.5 on Linux and Windows, fuzzes JSON, target, request-header, status-set and cache-directive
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

CI runs eight bounded fuzz targets for ten seconds each with two workers.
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

## Verify shutdown on the actual Linux executable

A deployment or scheduler can interrupt a batch after some checks have finished.
An independent Python standard-library contract now sends real `SIGINT` and
`SIGTERM` signals to an existing CLI child process. It verifies exit 130, retained
completed results, canceled in-flight/queued results in input order, exact summary
counts, query/body privacy and no HTTP request for the queued target.

Eight scenarios cover both signals, responses stalled before headers or after a
partial JSON body, and JSON versus atomic snapshot output. Canceled snapshot runs
must retain the previous good file and remove their staging file. Partial-response
status may be 0 or 200 because header delivery can race cancellation; incomplete
JSON observations must remain absent in either case.

```sh
python3 -m unittest discover -s scripts -p 'test_shutdown_contract.py' -v
python3 scripts/check_shutdown_contract.py --binary ./uptime-monitor
# When checking a downloaded clean build, also pass:
# --expected-revision <40-character-commit-sha>
```

The server receiving the slow request is the readiness barrier; no startup sleeps
are used. Only the harness's own child is signaled. Startup/shutdown/cleanup waits
are bounded and failed children are killed and reaped. Eight negative-control tests
reject false success, raw signal termination, timeout misclassification, lost or
reordered records, wrong summaries, leaked values and snapshot/staging regressions.

CI runs this on both supported Go versions on Linux and again on the extracted
Linux distribution binary, without rebuilding it. The script fails explicitly
outside Linux; it does not claim native Windows control-event or container PID 1
coverage. Existing Windows tests remain enabled. This verifies the CLI's immediate
cancellation contract, rather than a server's graceful request-draining policy.

## Preserve encoded service routes

The delivered-executable contract audits the **raw request target** received by
an independent Python loopback server. Encoded slashes (`%2F` and `%2f`),
double encoding (`%252F`), escaped delimiters, percent signs, literal plus signs
and UTF-8 escapes must arrive unchanged. Query bytes, duplicate parameters and
parameter order are checked exactly; URL fragments must never be transmitted.
This guards against accidentally probing a different route after double decoding.

The suite covers GET/HEAD, URL arguments, BOM/CRLF target files, standard input,
concurrent execution and all five output modes. Reports retain escaped paths,
redact query/fragment values, and distinguish targets with the same displayed
URL by check index. Negative controls deliberately mutate wire targets, methods
and request counts to prove the audit rejects them. The existing CI contract
command runs these cases on compiled binaries and extracted Linux/Windows
packages without rebuilding the downloaded executables.

Inspired by the URL-decoding fix in
[Blackbox Exporter 0.30.0 (2026-12-05)](https://github.com/prometheus/blackbox_exporter/releases/tag/v0.30.0).
This adds a regression gate; it does not claim an existing Uptime Monitor
routing defect was found, or require any production URL normalization change.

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
