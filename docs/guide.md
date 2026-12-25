# Uptime Monitor — User Guide

See the [project overview](../README.md) for the quick start and design summary.

A Go command-line tool for checking HTTP service availability once. It reports
the HTTP status and time to response headers for each configured URL.

## Download a verified build

Each successful [Go checks workflow](https://github.com/cansevermurathann/uptime-monitor/actions/workflows/tests.yml)
creates a `uptime-monitor-<commit SHA>` artifact containing:

- `uptime-monitor_linux_amd64.tar.gz`
- `uptime-monitor_windows_amd64.zip`
- `SHA256SUMS`

Open a successful run for the commit you want and download its artifact. GitHub
may require sign-in. These are **CI builds**, retained for seven days, rather
than tagged GitHub Releases. The archives contain only the CLI, a short README and this user guide
(`docs/guide.md`) inside an `uptime-monitor/` directory. Go is not required to run the packaged
CLI. These initial packages target 64-bit x86 Linux and Windows; ARM and macOS
users can build from source.

On Linux, after extracting GitHub's outer artifact ZIP:

```sh
sha256sum --check SHA256SUMS
tar -xzf uptime-monitor_linux_amd64.tar.gz
./uptime-monitor/uptime-monitor -version
./uptime-monitor/uptime-monitor -timeout 2s http://127.0.0.1:8000/
```

In Windows PowerShell, compare the archive hash with its line in `SHA256SUMS`,
then extract and run it:

```powershell
Get-FileHash .\uptime-monitor_windows_amd64.zip -Algorithm SHA256
Get-Content .\SHA256SUMS
Expand-Archive .\uptime-monitor_windows_amd64.zip -DestinationPath .\unpacked
.\unpacked\uptime-monitor\uptime-monitor.exe -version
```

Checksums detect corruption against the accompanying manifest; they are not a
signature or independent publisher-authentication mechanism. Use the artifact
from the expected repository and commit. `-version` identifies the embedded
revision, compiler and platform. CI verifies both archive hashes, runs the
packaged Linux CLI, and scans **both Linux and Windows binaries** with
`govulncheck` before uploading. The existing native Windows jobs test and run
the Windows application. A dependent Windows job downloads the exact CI
artifact, verifies both hashes, extracts the ZIP, checks the clean embedded
commit and Windows/amd64 platform, and executes `-version`, `-help`, and an
invalid-input check (exit code 2). It does not rebuild the executable. A tampered
ZIP is tested first to confirm that checksum failure prevents execution.
The Windows archive is never executed on Linux.

To build the same packages from the repository root with Go and Git installed:

```sh
go run ./cmd/dist -out dist
```

Use a new, unused output directory; existing paths are rejected. Avoid concurrent
writers to the same output path. Builds use the selected Go installation,
`-trimpath`, embedded VCS metadata, `CGO_ENABLED=0`, and explicit OS/amd64 targets
with the baseline `GOAMD64=v1` CPU setting.
Inherited target overrides and `GOFLAGS` are cleared for these builds. Staging
files are cleaned up on errors; the final directory appears only after all
builds, archives and checksums have been written. Default build/staging output
is ignored by Git. Existing output directories are never removed by the tool.
Archives use fixed entry order, timestamps and permissions, making packaging
repeatable for identical binary and documentation bytes; this does not promise identical
binaries across different compilers, source revisions or build settings.

### Recheck a downloaded Windows package

After extracting GitHub's outer artifact ZIP, use PowerShell 7 from this source
checkout to validate an artifact against its full 40-character commit SHA:

```powershell
.\scripts\Test-WindowsPackage.ps1 -ArtifactDirectory C:\Downloads\uptime-build `
  -ExpectedRevision '<full-commit-sha>'
```

The script rejects malformed, incomplete or duplicate checksum manifests and
hash mismatches before extraction or execution. It requires a clean embedded
revision matching the expected commit; locally built dirty binaries therefore
do not pass this CI-artifact check. Temporary extracted files are cleaned up
even when a check fails. It starts no service checks: the invalid-input case is
rejected before the network phase. The workflow uses a commit-pinned
[download-artifact](https://github.com/actions/download-artifact) action and
always downloads from its own run, after packaging succeeds.

## Install and run

Install Go 1.27.5 or a newer patched release, clone this repository, and build
the executable. The minimum supported compiler is Go 1.26.12; the module
prefers Go 1.27.5. Go 1.24 and 1.25 are no longer supported.

```sh
go build -o uptime-monitor .
./uptime-monitor -timeout 2s http://localhost:8000
go test -race ./...
go vet ./...
```

On Windows, build with `go build -o uptime-monitor.exe .` and run
`.\uptime-monitor.exe -timeout 2s http://localhost:8000`.

For a local demo, start a file server in a second terminal with
`python -m http.server 8000 --bind 127.0.0.1`. Check both a valid page and
a missing page:

```sh
./uptime-monitor http://127.0.0.1:8000/ http://127.0.0.1:8000/missing-page
```

URLs are positional arguments and flags precede them. Requests run sequentially by default.
Only HTTP 2xx responses count as UP. By default, redirects are reported as DOWN without following them.
Use `-max-redirects` to opt into bounded same-origin following. Connection failures before headers report status 0. The default
timeout is five seconds per request. Unless body checking is enabled, the response
body is closed after headers arrive. Reported latency measures time to headers. Exit codes are 0 for all
checks passing, 1 for any failed check, 2 for invalid arguments or output failures,
and 130 for a canceled network phase.

Tests use local HTTP servers for successful responses, redirects, server
errors, timeout cancellation, and continued checking after a failure.

## Identify a binary before reporting a problem

```sh
go build -o uptime-monitor .
./uptime-monitor -version
```

On Windows, use `.\uptime-monitor.exe -version`. The command prints one JSON
object to stdout and exits with code 0, without loading targets, reading stdin,
opening configuration files, or sending requests. Like other flags, `-version`
must precede positional URLs. Unknown flags and malformed flag values still
return exit code 2; other check options are ignored after successful flag parsing.
Output write failures return 2 and a diagnostic on stderr.

Example (values depend on your build):

```json
{"name":"uptime-monitor","version":"devel","revision":"<full-git-commit>","modified":false,"go_version":"go1.27.5","os":"linux","arch":"amd64"}
```

Include this output in a bug report to identify the compiler, platform and source
revision used by the executable. The version comes from Go's embedded module
version (which may be a pseudo-version), falling back to `devel` when no module
version is embedded. `revision` and `modified` come
from embedded VCS metadata: `modified: true` means the build included an unclean
checkout; `false` means it was clean at build time. When metadata is unavailable
(for example, a source archive or `go build -buildvcs=false`), those fields are
omitted, rather than claiming a clean revision. These are descriptive build
metadata, not a cryptographic authenticity check. Only these documented fields
are exposed; arbitrary build settings, module paths and linker flags are excluded.

Unit tests cover metadata fallback, output errors, and skipping target I/O.
The race test suite also builds and executes a native binary and checks its
embedded revision and dirty status against Git on Linux and Windows (skipped
when Git or a checkout revision is unavailable).

## Machine-readable output

Add `-json` to emit one JSON object per target, in input order:

```sh
./uptime-monitor -json -timeout 2s http://localhost:8000
```

Each object contains `check_index`, `url`, `state`, `status`, and numeric `duration_ms`
and `total_duration_ms`.
Connection failures additionally contain an `error` string and status 0.
Body-read failures retain the HTTP status already received.
JSON output uses the same exit codes as text output. Output write failures
return exit code 2 and write a diagnostic to stderr.


## Correlate results without exposing query values

Every CLI result now includes a one-based `check_index` in JSON and text output.
It identifies the target's position in this invocation's combined inventory,
and matches the existing Prometheus `check_index` label. This disambiguates
repeated URLs and targets that become identical after query redaction:

```sh
./uptime-monitor -json -concurrency 2 \
  'http://127.0.0.1:8000/health?tenant=alpha' \
  'http://127.0.0.1:8000/health?tenant=beta'
```

Both display URLs are `http://127.0.0.1:8000/health`. The first JSON object has
`"check_index":1`, the second `"check_index":2`; query values are not emitted.
Use that ordinal to locate the original target in your local input inventory.
The index reveals ordering, not the redacted value, and is not a persistent
service ID across runs with different inventories.

For `-file` (including `-file -`), loaded targets precede positional URL
arguments. Blank and comment lines are ignored and do not consume indices;
these are target ordinals, not file line numbers. Exact duplicate URLs still
receive distinct indices. Concurrency and completion order do not change the
assignment. Failed and canceled checks retain their input indices, including
checks canceled before a request is sent. Configuration errors still emit no
per-target results. `-help` and `-version` retain their separate output formats.

Text output appends `check_index=1` (or the relevant ordinal) to each result.
JSON adds the integer field without changing existing fields. Prometheus and
`.prom` output keep their existing label contract and require no new metric.
Tests exercise redacted concurrent targets with different status codes,
duplicates, combined file/stdin and argument inputs, cancellation, and every
per-target output format.

## Interpret latency with connection reuse observations

A reused transport connection avoids some connection setup work, so two checks
with the same response time budget may have different setup costs. Each check
now records the last successful connection acquisition using Go's
[`httptrace.GotConn`](https://pkg.go.dev/net/http/httptrace#ClientTrace) hook.
No new flag is needed:

```sh
./uptime-monitor -json -method HEAD http://localhost:8000/ http://localhost:8000/
```

JSON includes `connection_reused: false` for a newly acquired connection and
`true` when the connection was used previously. Text output includes the same
boolean. The value is omitted when no acquisition was observed, including
connection/TLS failures before acquisition, cancellation before a request, or a
custom transport without trace hooks. It can still be present when a later
request or body-read error makes the check DOWN. This is diagnostic metadata;
it does not change result states, exit codes or latency policy.

For a deterministic local reuse demo, use a keep-alive HTTP/1.1 server that
returns 204, or the HTTP/2 server in the automated tests. A server that closes
connections can produce two `false` observations, so the example does not
promise reuse. Each CLI invocation owns a fresh transport: connections are
shared within its batch, never across separate program runs. HTTP/2 can reuse
a connection concurrently, without an idle interval. A transport connection
may be to an environment-configured HTTP proxy; no peer addresses are exposed.

Redirects and automatic transport retries may acquire more than one connection.
The value describes the **last acquisition observed when the request outcome is
recorded after `Client.Do` returns**, not a summary of every hop or attempt.
It is copied into the result at that point; later trace events cannot mutate output. Hooks use per-check synchronized
state, preserve any existing caller trace hooks, and retain no sockets or raw
connection details. Concurrent results are still emitted in input order.

Prometheus output and `.prom` snapshots expose the same observation:

```text
uptime_monitor_connection_reused{target="https://service.internal/health",check_index="1"} 0
uptime_monitor_connection_reused{target="https://service.internal/health",check_index="2"} 1
```

Samples are omitted for unknown observations; zero specifically means a new
connection was observed. Existing duration metrics retain their meanings.
Local tests cover HTTP/1.1 and verified HTTP/2 reuse, server-requested closes,
redirects, absent observations, body failures, composed hooks, concurrent
snapshots and all output modes. This work was informed by Go's
[Better HTTP/1 connection reuse](https://go.dev/blog/http-connection-reuse)
article (14 October 2026); the monitor observes transport behavior rather than
forcing reuse or draining unbounded response bodies.

## Check response content types without brittle parameter matching

A reverse proxy or login page can return HTTP 200 while serving HTML instead
of an API response. Require a concrete media type with `-expect-content-type`:

```sh
./uptime-monitor -json -expect-content-type application/json https://example.com/health
./uptime-monitor -json -expect-content-type application/json \
  -expect-json '{"pointer":"/status","value":"healthy"}' https://example.com/health
```

The first command checks response headers only. It accepts `application/json`
and `Application/JSON; charset=utf-8`, with any valid MIME parameters. It rejects
HTML, a missing Content-Type, malformed parameters, repeated Content-Type fields
(even identical ones), and comma-separated lists. Media types are exact after
case normalization: `application/problem+json` does not equal `application/json`.
The option does not add an Accept request header, parse or sniff the body, or
verify the charset. Combine it with `-expect-json` for payload validation.

The expected value must be one concrete `type/subtype`, without wildcards,
parameters, line breaks or more than 256 bytes. Empty disables the expectation.
Invalid expectations return exit code 2 before requests. Response parameter
parsing uses Go's [mime.ParseMediaType](https://pkg.go.dev/mime#ParseMediaType)
and requires a successful parse, including parameters.

An otherwise successful response with a mismatching type becomes `MISMATCH`
and exits 1. JSON `headers_match` is the combined result of this media-type
expectation and all exact `-expect-header` assertions; it is omitted when none
are enabled or no response was accepted. Exact header matching remains exact:
`-expect-header 'Content-Type:application/json'` still rejects a charset suffix.
Both constraints must pass if supplied together. Status and body-read failures
retain `DOWN` precedence; mismatches precede latency and expiry warnings.

The option works for GET and HEAD and inspects the final response under the
redirect policy. Text output shows the result state; Prometheus and `.prom`
snapshots reflect it through the existing success/state metrics. Raw response
header values are never added to output or metric labels.

Local HTTP tests cover parameter handling, duplicate and missing fields,
preflight validation, GET/HEAD, redirects, combined JSON/header checks,
body-read failures, output privacy and metric snapshots.

## Check compiler and dependency vulnerabilities

Go 1.27.5 and 1.26.12, released on **8 December 2026**, include security fixes
for `net/http`; 1.27.5 also fixes `encoding/json`. This CLI uses both packages.
See the [official release history](https://go.dev/doc/devel/release). Even a
standard-library-only application needs a patched compiler and a rebuilt binary.
The `go.mod` minimum is 1.26.12, with preferred toolchain 1.27.5.

CI pins the verified security patches **1.26.12** and **1.27.5** in the two
supported branches. Explicit patch versions avoid selecting an older release
when setup-go's version manifest lags behind go.dev; `check-latest: true`
refreshes version resolution. Review these pins when Go publishes security updates. `GOTOOLCHAIN=local`
ensures each job uses its selected compiler, rather than silently switching to
the module's preferred version. An older selected compiler fails visibly.

Two additional Linux jobs install **govulncheck v1.10.0**, independently of the
application module, and scan both reachable source code and the built binary.
Reproduce locally with a patched Go installation (PowerShell users can invoke
`govulncheck.exe` and `.\uptime-monitor.exe`):

```sh
go version
go install golang.org/x/vuln/cmd/govulncheck@v1.10.0
govulncheck -show verbose ./...
go build -o uptime-monitor .
./uptime-monitor -version
govulncheck -mode binary -show verbose ./uptime-monitor
```

The scanner executable must be on PATH (normally `go env GOPATH` plus `/bin`).
CI invokes its explicit installation path. The scanner adds no runtime
requirement or application module dependency. Both checks use the current Go
vulnerability database. Findings, scanner errors and database/network failures
fail CI; they are not ignored. Plain-text output preserves govulncheck's nonzero
exit status on findings (JSON/SARIF output has different exit semantics).

A successful scan means no affecting **known** vulnerability was reported for
that database, compiler and build configuration at scan time. Source analysis
and binary symbol analysis complement each other; binary reports can be more
conservative and omit call stacks. This is not proof that the software has no
vulnerabilities. See [Go vulnerability management](https://go.dev/doc/security/vuln/)
and the [scanner documentation](https://pkg.go.dev/golang.org/x/vuln/cmd/govulncheck).

## Detect HTTP protocol regressions

Use `-http-mode auto` (default) for ordinary negotiation or `-http-mode http1`
to restrict this invocation's transport to HTTP/1. The latter still verifies
HTTPS certificates and retains CA/mTLS, proxy, timeout and TLS policies. It is
separate from observing/accepting the final response version. A forced HTTP/1
mode with an expected HTTP/2 response is rejected as contradictory (exit 2).
See [mode examples and exact scope](../README.md#probe-the-http1-route-explicitly).

The optional `-expect-http-version` accepts `1.0`, `1.1`, or `2.0` and compares
that value with the protocol of the final accepted response:

```sh
./uptime-monitor -json -expect-http-version 2.0 https://example.com/health
./uptime-monitor -ca-file internal-ca.pem -expect-http-version 2.0 https://service.internal/health
```

This catches a service or reverse proxy silently falling back from HTTP/2 to
HTTP/1.1 while still returning 200. It observes normal Go transport negotiation;
it does not force a protocol, weaken certificate verification, or enable h2c or
HTTP/3. With the standard transport, HTTP/2 is negotiated over HTTPS. Without
this option, all supported HTTP versions remain acceptable. Invalid values fail
with exit code 2 before any requests are sent.

Text output includes `http_version="HTTP/1.1"` or the observed version. JSON
adds `http_version` (for example, `"HTTP/2.0"`). The observation is retained for
non-success status codes and body-read failures, but omitted when a connection
or TLS failure prevents an accepted response. Redirects use the final response
under the configured redirect policy. An otherwise successful response using
the wrong version becomes `MISMATCH` with exit code 1. Request/body-read errors
and rejected status codes remain `DOWN`; version mismatches take precedence
over latency and certificate-expiry warnings.

Prometheus output and `.prom` snapshots include an info gauge only for observed
versions, alongside the existing success and state metrics:

```text
uptime_monitor_http_version_info{target="https://service.internal/health",check_index="1",version="HTTP/2.0"} 1
```

Local tests use verified TLS servers with and without HTTP/2, a plain HTTP
server, redirects, failure responses, and metric snapshots. Protocol fields
come from Go's parsed response version numbers, rather than a response header.
See the [net/http response documentation](https://pkg.go.dev/net/http#Response).

## Check services concurrently

Use `-concurrency 4` to run up to four requests at once. The allowed range is
1–32. Results are buffered and printed in input order after all checks finish.
Each request keeps its own timeout, which starts when that request begins.

```sh
./uptime-monitor -json -concurrency 4 -timeout 2s http://localhost:8000 http://localhost:8001
```

## Reuse a target list

Create a UTF-8 text file with one URL per line. Blank lines and lines beginning
with `#` are ignored, and surrounding whitespace is trimmed. Both Windows
and Unix line endings are supported. An optional UTF-8 BOM at the start
of the input is ignored.

```text
# Local services
http://127.0.0.1:8000/
http://127.0.0.1:8001/
```

```sh
./uptime-monitor -file targets.txt -concurrency 4 -json
```

File targets precede any positional URLs. All targets are validated before
requests start. Missing files, unreadable files, lines above the scanner's
64 KiB limit, and invalid URLs return exit code 2.

## Continuous integration

The [Go checks workflow](https://github.com/cansevermurathann/uptime-monitor/actions/workflows/tests.yml)
checks formatting, runs local-server tests with the race detector, analyzes
code with `go vet`, and builds the CLI. Every push and pull request targeting
`main` runs the following matrix; the workflow can also be started manually:

| Runner | Go versions | Validation |
| --- | --- | --- |
| Linux (`ubuntu-latest`) | 1.26.12, 1.27.5 | Formatting, race-enabled local-server tests, vet, build |
| Windows (`windows-latest`) | 1.26.12, 1.27.5 | Same checks, plus executing `uptime-monitor.exe -help` in PowerShell |

Each runner builds and tests natively. The Windows executable check verifies
that the built program starts successfully and exposes its target-list option.
The format check uses Bash on both runners; Go commands use the runner's
default shell. `.gitattributes` keeps Go, workflow, and Markdown files in LF
form on checkout, avoiding platform-dependent formatting failures.

Two additional Linux jobs scan source and binaries with govulncheck on Go 1.26
and 1.27; see [vulnerability checks](#check-compiler-and-dependency-vulnerabilities).

A separate Linux/Go 1.27 job runs bounded parser fuzzing and preserves any
failing corpus for reproduction; see [parser fuzzing in CI](#keep-parser-fuzzing-in-continuous-integration).

The test suite uses local HTTP/TLS servers, generated certificates, temporary
files, and injected stdin. Service checks do not require access to public
endpoints. The Windows race tests require a working C compiler; GitHub's
hosted runner provides the toolchain. For local prerequisites, see the
[Go race detector documentation](https://go.dev/doc/articles/race_detector).

## Enforce a response-time budget

```sh
./uptime-monitor -max-latency 500ms -timeout 2s -json http://localhost:8000
```

A successful HTTP 2xx response taking more than the budget is reported as
`SLOW` with its actual status code and exit code 1. The budget measures time
to response headers. `-timeout` still cancels requests that take too long.
The default budget is 0 (disabled). Negative budgets are configuration errors.

## URL reporting

Reports omit URL query strings and fragments, which can contain access tokens.
The HTTP request still uses the configured query string. Request errors use
generic messages (`request failed` or `request timed out`) so Go's error
strings cannot repeat the full request URL. URL paths and hostnames remain
visible in reports.

## Require an exact status

Use `-expect-status 204` when a health endpoint must return a specific HTTP
code. The default is 0, which accepts any 2xx response. Explicit expectations
accept codes from 200 through 599, including redirects without following them.

```sh
./uptime-monitor -expect-status 204 -json http://localhost:8000/health
```

A different response is DOWN with exit code 1. Connection errors remain DOWN
regardless of the expected code. The latency budget also applies to responses
that match an explicit expected status.

### Accept selected status codes

Pass a comma-separated set to the same flag when several final statuses are
valid, but accepting every 2xx would be too broad:

```sh
./uptime-monitor -expect-status 200,204 -json -file targets.txt
```

Only listed codes pass the status policy: 200 and 204 pass this example; 201 is
DOWN even though it belongs to 2xx. The default (omitted flag or `-expect-status
0`) still accepts all 2xx. Single-code commands such as `-expect-status 204`
retain their behavior. Sets replace the default rule, rather than adding to it.
The same set applies to all targets in one invocation.

Codes must be 200 through 599. Space/tab around list items is allowed, duplicate
codes are deduplicated, and ordinary Go integer flag syntax remains compatible
(decimal codes are recommended). The complete option value is limited to 4096
bytes. Empty lists/items, ranges (`200-204`), wildcards (`2xx`), out-of-range
codes and `0` mixed with any other item are configuration errors (exit 2).
Diagnostics never echo the supplied value. Repeating the option retains the
last occurrence, as before; use one comma-separated value to specify a set.

All validation finishes before HTTP requests or Prometheus snapshot staging;
invalid values preserve any existing `.prom` file. `-validate-config` validates
the set without service requests. `-version` retains its existing precedence.

Status acceptance does not override other policies: an allowed 503 with a body
mismatch is MISMATCH; an allowed status exceeding a latency budget is SLOW.
Connection/body-read failures remain DOWN. Only the final response accepted by
the redirect policy is evaluated; selecting a 3xx does not enable redirects or
perform extra requests. The standard output formats, summaries, JUnit reports,
exit codes and fixed `status` failure reason remain consistent. No new metric
labels or metadata fields are added.

#### Local status-set demo

First terminal, using only Python's standard library:

```sh
python - <<'PYDEMO'
from http.server import BaseHTTPRequestHandler, HTTPServer
class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        code = {"/ready": 200, "/idle": 204, "/unexpected": 201}.get(self.path, 404)
        self.send_response(code)
        self.end_headers()
HTTPServer(("127.0.0.1", 8000), Handler).serve_forever()
PYDEMO
```

Second terminal:

```sh
./uptime-monitor -proxy-mode direct -expect-status 200,204 -json \
  http://127.0.0.1:8000/ready http://127.0.0.1:8000/idle \
  http://127.0.0.1:8000/unexpected
# UP (200), UP (204), DOWN (201); process exits 1.
```

Local HTTP tests cover GET/HEAD, every output mode, default/single/set behavior,
final redirects, body-policy interactions, invalid configuration and snapshot
preservation. CI runs actual Linux/Windows executables with Python's independent
JUnit parser and checks actual Prometheus exposition with pinned `promtool`.
The explicit-set approach was informed by Blackbox Exporter's documented
[`valid_status_codes` option](https://github.com/prometheus/blackbox_exporter/blob/master/CONFIGURATION.md#http_probe).

## Check with HEAD

Use HEAD for endpoints that support availability checks without transferring
a response body. GET remains the default; the selected method applies to all
targets in the invocation.

```sh
./uptime-monitor -method HEAD -json http://127.0.0.1:8000/
./uptime-monitor -method HEAD -expect-status 204 -timeout 2s http://localhost:8001/health
```

The local Python server in the demo supports HEAD. Some services reject HEAD
with 405; that response is reported as DOWN under the default status policy.
There is no automatic fallback to GET. Only uppercase GET and HEAD are accepted;
other methods return exit code 2 before any requests are sent. Timeout, exact
status expectations, latency budgets, redirects, and output formats keep the
same behavior for both methods.

## Bound a whole batch of checks

Use a shared deadline when a CI step or scheduled check must finish its network
work within a fixed budget:

```sh
./uptime-monitor -deadline 10s -timeout 3s -concurrency 4 -file targets.txt -json
```

The deadline starts after target loading and validation, immediately before the
workers start. It includes time waiting in the worker queue. At expiry, active
requests are canceled and queued checks return without sending new requests.
Each unfinished target is reported as DOWN with status 0 and
`request timed out`; results already obtained are preserved in input order.
Any failed check still returns exit code 1. A deadline is a local budget
failure and does not prove that every affected service is unavailable.

The per-request timeout remains in effect: whichever limit expires first wins.
The default deadline is 0 (disabled); negative values return exit code 2 before
sending requests. Loading files and writing results are outside this network
budget, and normal cancellation/scheduling overhead may add a small delay.

## Trust an internal HTTPS certificate authority

For services signed by a private development or company CA, provide the public
CA certificate bundle as a PEM file:

```sh
./uptime-monitor -ca-file company-ca.pem -timeout 2s -json https://localhost:8443/health
```

The bundle extends the operating system's trusted roots for this invocation.
It applies to all HTTPS targets in the invocation. Normal certificate chain,
expiration, and hostname verification remain enabled. A missing file, a file
without any parseable PEM certificates, or failure to load the system roots
returns exit code 2 before any requests start. TLS verification failures are
reported as DOWN with status 0 and exit code 1.

Only include public certificates in this file; private keys are unnecessary.
Trust only CA certificates you intend to authorize. The tool does not modify
the system trust store or the process-wide default HTTP transport. Without
`-ca-file`, the normal system trust settings apply.

Tests generate temporary certificates and local TLS servers to cover trusted
and untrusted issuers, incorrect hostnames, and expired certificates. No
certificate keys or external HTTPS services are needed to run the tests.

## Diagnose failed requests

Failed requests include a stable `error_kind` field in JSON and
`error_kind=...` in text output:

| Kind | Meaning |
| --- | --- |
| `canceled` | The request was explicitly canceled |
| `batch_deadline` | The shared network budget expired for this request |
| `timeout` | An individual request or network operation timed out |
| `dns` | A DNS lookup failed without a recognized timeout |
| `tls_verification` | The server certificate could not be verified |
| `network` | Another network operation failed, such as connection refusal |
| `request` | Another request failure not covered above |

Timeout classification takes precedence over DNS or other network errors.
A shared budget is identified only when the request error wraps
`context.DeadlineExceeded` and the batch context has expired. Categories describe
the error observed by Go; they are not a complete diagnosis of the remote service.

```sh
./uptime-monitor -json -timeout 2s -deadline 5s https://localhost:8443/health
```

For example, an untrusted local HTTPS certificate produces:

```json
{"url":"https://localhost:8443/health","state":"DOWN","status":0,"duration_ms":1.2,"error":"request failed","error_kind":"tls_verification"}
```

Duration varies by request. Completed HTTP checks (including failed status
checks and SLOW results) omit `error_kind`. Body-read failures include it. Exit
codes and the existing sanitized `error` messages are unchanged. Categories
are derived from typed errors without printing underlying error text, so
request URLs containing query tokens are not exposed by diagnostics.

## Monitor the expiry of verified certificate chains

A leaf/server certificate can outlive the intermediate CA that signed it.
`-cert-expiry` intentionally monitors only the leaf. To catch an expiring path
through an intermediate or trust anchor, enable the separate chain policy:

```sh
./uptime-monitor -json -ca-file internal-ca.pem -min-tls-version 1.2 \
  -cert-chain-expiry 168h https://service.internal/health
```

Go must first verify the connection normally. For every path in
[`tls.ConnectionState.VerifiedChains`](https://pkg.go.dev/crypto/tls#ConnectionState),
the monitor takes the earliest `NotAfter` among its certificates, including the
leaf, intermediate CAs and trust anchor. If Go returns alternative verified
paths, the reported horizon is the **latest of those path minima**. An expiring
alternative therefore does not trigger a warning while another currently
verified path has a longer lifetime. No path is inferred from unverified peer
certificates and no AIA/issuer fetching or additional verification is performed.

An otherwise passing HTTPS check becomes `EXPIRING` and exits 1 when that
horizon is at or before the check's evaluation time plus the configured window.
Zero disables the policy; a negative duration is rejected before requests with
exit code 2. Request/body errors, failed status checks, assertion mismatches and
latency warnings retain their existing precedence. Both leaf and chain policies
can be enabled; either enabled expiry condition can produce `EXPIRING`.

Verified HTTPS responses add `tls_chain_expires_at` to JSON and text output,
even when the warning policy is disabled. The existing `tls_expires_at` still
means leaf expiry. Plain HTTP, failed TLS verification and responses without a
verified path omit the new field rather than inventing a date. Like the leaf
policy, plain HTTP is not rejected by the chain policy alone; combine with
`-min-tls-version` when the entire batch must use HTTPS.

Prometheus output and atomic `.prom` snapshots include the same horizon:

```text
uptime_monitor_tls_chain_expiry_timestamp_seconds{target="https://service.internal/health",check_index="1"} 1800000000
```

The timestamp is illustrative. No sample is emitted when no verified horizon
was observed. This describes the paths verified **during this check**. It is
not a guarantee about future trust-store changes, revocation or which alternate
paths a different client might build. Private CA names and certificate contents
are not included in results or metric labels.

Tests generate a local root/intermediate/leaf chain whose leaf lasts 24 hours
but whose intermediate lasts only two. They cover the difference from leaf-only
warnings, alternative-path selection, trust-anchor limits, exact thresholds,
GET/body failures, untrusted TLS, plain HTTP, output modes and preflight errors.

## Warn before an HTTPS certificate expires

Use a renewal window to detect a certificate approaching expiration while
the service is still reachable:

```sh
./uptime-monitor -cert-expiry 168h -json https://localhost:8443/health
./uptime-monitor -ca-file company-ca.pem -cert-expiry 720h https://localhost:8443/health
```

A check that would otherwise be UP becomes `EXPIRING` with exit code 1 when
the server's leaf certificate expires at or before the current time plus the
window. HTTP status and response time are retained. The default window is
0 (disabled). Use hours for days (`168h` is seven days); negative values
return exit code 2 before requests start.

Responses received over HTTPS include `tls_expires_at`, a UTC RFC 3339 timestamp,
in JSON and text output, even when the window is disabled. Plain HTTP and
failed TLS handshakes omit this field. Plain HTTP checks are unaffected by the
window. Existing DOWN and SLOW outcomes take precedence over EXPIRING.

Normal TLS verification remains enabled. An already expired or untrusted
certificate still fails the handshake and reports DOWN with
`error_kind=tls_verification`. This feature checks the leaf certificate only;
it does not warn about intermediate/root expiry or implement revocation checks.
Tests use generated local certificates, with no external services or checked-in keys.

## Verify a health response body

A reachable service can return a login page or a degraded health message with
HTTP 200. Require a case-sensitive literal substring to catch this:

```sh
./uptime-monitor -expect-body '"status":"healthy"' -timeout 2s -json http://localhost:8000/health
```

This is a literal byte substring check, not JSON parsing or a regular expression.
The check reads at most the first 64 KiB of the decoded response body. A match
must be fully contained in that prefix. It waits for EOF, the prefix limit,
or a read error; finding a substring early does not stop the read. An empty
expectation disables body checks. Expectations longer than 64 KiB or using
a non-empty expectation with HEAD return exit code 2 before any requests.

JSON includes `body_matches` when the assertion was evaluated. A check that
passes the status policy but lacks the substring becomes `MISMATCH` with exit
code 1. A failed HTTP status remains DOWN. MISMATCH takes precedence over
latency and certificate-expiry warnings. Neither response contents nor the
expected substring is included in reports.

Both the per-request timeout and shared deadline apply while reading the body.
Read failures report DOWN with a sanitized error and `error_kind`, preserving
the received HTTP status; `body_matches` is omitted because the assertion was
not completed. `duration_ms` still measures time to response headers, while
the invocation may additionally spend time reading the bounded body.

For a local demo, put `{"status":"healthy"}` in `health.json` beside your demo
Python server's files, then run:

```sh
./uptime-monitor -expect-body '"status":"healthy"' http://127.0.0.1:8000/health.json
```

## Read a generated target list from stdin

Use `-file -` to pipe a finite list from another command without a temporary file:

```sh
cat targets.txt | ./uptime-monitor -file - -concurrency 4 -timeout 2s -json
```

PowerShell:

```powershell
Get-Content .\targets.txt | .\uptime-monitor.exe -file - -concurrency 4 -json
```

Stdin uses the same format as target files: one URL per line, optional blank
lines and full-line `#` comments, whitespace trimming, LF/CRLF endings, and an
optional UTF-8 BOM at the very beginning. UTF-16 input is not supported.
An unterminated final line is accepted. The scanner's 64 KiB line limit
also applies. A real file named `-` can be read as `-file ./-`.

Input targets precede positional URLs and retain their order in output.
The entire input is read to EOF and all URLs are validated before any network
requests start. An input error, an oversized line, or an invalid URL returns
exit code 2 without sending requests; empty input requires positional targets.
Stdin is only read when explicitly selected with `-file -` and is not closed
by the application.

The producer must finish its output and close the pipe. Target loading is
outside the `-deadline` network budget, so this option does not impose a timeout
on waiting for stdin. This is a single batch, not a continuous stream monitor.

## Budget the complete check duration

Body validation can be slow even when response headers arrive promptly.
Use a total check budget to catch that:

```sh
./uptime-monitor -expect-body '"status":"healthy"' -max-total-latency 500ms -timeout 2s -json http://localhost:8000/health.json
```

Every JSON result includes numeric `total_duration_ms`; text output includes
`total_duration`. This measures from the start of a target's check until it
returns, including any configured bounded body read and synchronous body close.
It is also recorded for failed requests and body-read failures. It excludes
time in the worker queue, input loading, output writing, and asynchronous
transport cleanup. Without `-expect-body`, the response body is not explicitly
read, so this does not measure a full response download.

`duration_ms` (text: `duration`) remains the time to response headers, or to
request failure if headers were not received. `-max-latency` still uses that
header metric. Both budgets may be combined; either can turn an otherwise UP
result into SLOW with exit code 1. DOWN and MISMATCH retain precedence.

The total budget defaults to 0 (disabled). Negative values return exit code 2
before requests start. This budget evaluates completed checks; it does not
cancel them. Use `-timeout` and `-deadline` for cancellation.

## Check services protected by mutual TLS

Supply an operator-provided client identity when a service requires client
certificate authentication:

```sh
./uptime-monitor -ca-file company-ca.pem -client-cert client-chain.pem -client-key client-key.pem -json https://localhost:8443/health
```

Both client files must be provided together. The certificate file is PEM,
with the client leaf certificate first followed by any intermediate
certificates; the matching PEM private key must be unencrypted. Missing,
malformed, or mismatched files return exit code 2 before requests start.
Encrypted keys, PKCS#12 bundles, and hardware-backed keys are not supported.

The identity applies to HTTPS targets in this invocation and is presented
when requested by the server. Configure only targets that should receive this
identity; the tool does not map different client identities to individual URLs.
Plain HTTP requests do not use TLS client certificates. The server still
decides whether to authorize the client; a rejected handshake reports DOWN
and exit code 1.

Server trust and client authentication are separate: `-ca-file` controls server
trust, while the client certificate identifies the monitor to the server.
Without `-ca-file`, normal system trust remains in use. Server certificate,
hostname, and expiration verification stay enabled. The existing
`-cert-expiry` window describes the server's leaf certificate, not the client's.

Keep private keys outside the repository and restrict their filesystem
permissions. Certificate/key contents are not included in reports. Tests
generate temporary identities and local servers requiring verified client
certificates; no real credentials or checked-in key files are used.

## Cancel a running batch

Press Ctrl+C during the network phase to cancel active requests and body reads.
On Unix systems, SIGTERM follows the same cancellation path.
Queued targets return canceled results without starting new network requests.
Completed results are retained, and all targets are reported in input order
before the process exits with code 130.

Canceled requests use `error_kind=canceled` and sanitized messages
(`request canceled` or `response body read canceled`). A body-read cancellation
retains the HTTP status already received. Previously completed checks keep
their states and timings. A shared deadline expiring still returns exit code 1
with `error_kind=batch_deadline`; cancellation is a separate outcome.

```sh
./uptime-monitor -timeout 60s -file targets.txt -json
# Press Ctrl+C while network checks are running.
```

Interrupt handling is installed after input loading, validation, and TLS
configuration. Ctrl+C before that point uses the operating system's normal
termination behavior. The application restores normal interrupt handling
when the batch returns. Ctrl+C (`os.Interrupt`) is supported on all builds;
Unix builds also handle SIGTERM. Other platform-specific signals retain their
normal behavior.

Result output is still synchronous: cancellation does not interrupt a blocked
output writer. An output write failure returns code 2. Tests inject a cancelable
parent context and use local servers to verify in-flight/queued cancellation
and preservation of completed checks without sending signals to the test runner.

## Summarize a batch without changing JSON output

Add `-summary` to write one aggregate line to stderr after per-target results:

```sh
./uptime-monitor -summary -json -file targets.txt > results.jsonl
```

Example stderr line:

```text
SUMMARY total=5 up=2 down=1 slow=1 mismatch=1 expiring=0 canceled=0
```

`up`, `down`, `slow`, `mismatch`, and `expiring` count the final reported states.
`canceled` counts results with `error_kind=canceled` and is a subset of
`down`, not an additional state. Duplicate input URLs are separate checks.
Counts describe this single batch and are not historical uptime statistics.

Stdout keeps exactly one existing text or JSON record per target, in input
order. No URLs, response contents, certificate identities, or expectations are
included in the summary. Normal exit codes are unchanged, including 130 for
a canceled batch; a failure to write the summary returns exit code 2.

The summary is off by default. Configuration failures and per-target output
write failures return before a summary is emitted. Both completed and canceled
results are included when an interrupted batch is successfully reported.

## Result policy and precedence

The HTTP checker records response observations and request failures. A separate
policy evaluator then selects the final state in this order:

| Priority | Condition | State |
| --- | --- | --- |
| 1 | Request or body-read error | DOWN; preserve the error and any received status |
| 2 | HTTP status does not meet the configured status policy | DOWN |
| 3 | An HTTP version expectation or evaluated response header, body or JSON assertion does not match | MISMATCH |
| 4 | Header or total duration strictly exceeds its enabled budget | SLOW |
| 5 | Leaf expiry or best verified chain expiry is at or before its enabled renewal window | EXPIRING |
| 6 | All enabled checks pass | UP |

A duration exactly equal to its budget passes. Certificate expiry exactly on
the renewal boundary warns. A matching explicit status (including a configured
non-2xx status) remains subject to body, latency, and expiry checks.

For example, against the local `health.json` demo:

```sh
./uptime-monitor -expect-status 200 -expect-body '"status":"healthy"' -max-latency 500ms -max-total-latency 1s -json http://127.0.0.1:8000/health.json
```

The evaluator in `policy.go` takes an observation and an explicit evaluation
time, returns a new result, and performs no network calls or clock reads.
Its table-driven tests exercise exact boundaries and conflicting conditions
without sleeping or depending on a live service. The existing local-server
tests still cover CLI integration, cancellation, TLS, and output behavior.

```sh
go test -run TestCheckPolicy ./...
```

Latency integration tests use an explicit server delay and a millisecond
budget, allowing for coarse platform clocks. They do not assume a fast local
request must measure greater than one nanosecond. Exact budget equality and
state precedence are tested by the clock-independent policy cases.


## Assert response headers

A reverse proxy or a misrouted health endpoint can return HTTP 200 with the wrong
content type or deployment marker. Add repeatable response assertions:

```sh
./uptime-monitor -expect-header 'Content-Type:application/json' -expect-header 'X-Deployment:blue' -json http://127.0.0.1:8080/health
./uptime-monitor -method HEAD -expect-header 'Content-Type:application/json' http://127.0.0.1:8080/health
```

For the existing Python file-server demo, create `health.json` containing
`{"status":"healthy"}` and start `python -m http.server 8000 --bind 127.0.0.1`
in its directory. These checks demonstrate a passing GET and a failing HEAD:

```sh
./uptime-monitor -expect-header 'Content-Type:application/json' -json http://127.0.0.1:8000/health.json
# UP, headers_match=true, exit 0
./uptime-monitor -method HEAD -expect-header 'Content-Type:text/html' -json http://127.0.0.1:8000/health.json
# MISMATCH, headers_match=false, exit 1
```

All expectations must match. Names are case insensitive; values are exact and
case sensitive after trimming surrounding spaces and tabs. Each expectation
matches one complete field value, including any commas or colons. Repeated
fields are searched individually; comma-separated lists are not split. An
empty expected value requires a present, empty field. Only initial response
headers are checked, not trailers. No request headers are added.

When enabled and a response is received, JSON includes `headers_match: true`
or `false`; a mismatch produces `MISMATCH` and exit code 1. Request/body-read
errors and rejected HTTP statuses keep precedence. Header/body mismatches take
precedence over latency and certificate warnings. Without this option, the
new JSON field is omitted. Expected and received header values are not printed
in results or summaries. Do not pass secrets as expectations: command-line
arguments may be visible to other local processes.

Local tests cover GET/HEAD, repeated and missing fields, empty values, casing,
multiple expectations, status precedence, output privacy, and invalid input
being rejected before requests. The implementation uses only `net/http` and
other standard library packages.

## Bound response-header size

Each target now uses a **64 KiB (65536 byte)** response-header limit. This
replaces the transport's larger default for this CLI. A misconfigured endpoint
with oversized headers fails as `DOWN` (exit 1) without stopping other targets.

```sh
./uptime-monitor -max-header-bytes 131072 -json http://127.0.0.1:8000/large
```

`-max-header-bytes` accepts a positive byte count from 1 through 16777216
(16 MiB). Zero does not disable the limit. Invalid values return exit 2 before
network requests. The setting applies to GET and HEAD, with or without header
assertions. It is installed on the invocation's own transport, shared by its
workers; the global default transport is not modified.

The standard library enforces the limit while parsing headers, before a
response is accepted. Rejected responses have status 0 and no `headers_match`
field. Their diagnostic remains a sanitized request failure; raw transport
errors and header values are not printed. This is a response-header parsing
limit, not a bound on total process memory or body size. HTTP/1 and HTTP/2 use
the standard library's respective accounting rules, so the byte counts need
not be identical. The existing body-prefix limit and timeouts are independent.

For a local demo, start this server in a second terminal:

```sh
python - <<'PY'
from http.server import BaseHTTPRequestHandler, HTTPServer
class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(204)
        if self.path == '/large':
            self.send_header('X-Large', 'x' * (96 * 1024))
        self.end_headers()
HTTPServer(('127.0.0.1', 8000), Handler).serve_forever()
PY
```

```sh
./uptime-monitor -json http://127.0.0.1:8000/large  # DOWN, exit 1
./uptime-monitor -max-header-bytes 131072 -json http://127.0.0.1:8000/large  # UP, exit 0
./uptime-monitor -concurrency 2 -summary http://127.0.0.1:8000/large http://127.0.0.1:8000/small
# DOWN then UP; summary total=2 up=1 down=1; exit 1
```

Local-server tests cover small/oversized responses and custom limits for both
GET and HEAD over HTTP/1 and verified TLS HTTP/2. Additional tests check
pre-request validation, output privacy, batch continuation and transport
isolation. This uses the standard library's
[`Transport.MaxResponseHeaderBytes`](https://pkg.go.dev/net/http#Transport)
without introducing dependencies.

## Export a Prometheus snapshot

Use `-prometheus` for Prometheus text format 0.0.4 on stdout. The CLI still
performs one batch and exits; this mode does not start an HTTP server.

```sh
./uptime-monitor -prometheus -summary -file targets.txt
```

`-prometheus` and `-json` are mutually exclusive (exit 2 before requests).
Summary/diagnostics stay on stderr. Existing exit codes are preserved: 0 when
all checks pass, 1 for failed checks, 2 for configuration/output failures and
130 for cancellation. Canceled batches still emit the observations available
at cancellation, using the existing DOWN/error behavior.

All exported metrics are gauges:

| Metric | Meaning |
| --- | --- |
| `uptime_monitor_target_success` | 1 only for UP; 0 for DOWN, SLOW, MISMATCH or EXPIRING |
| `uptime_monitor_http_status_code` | Received status, or 0 if no response was accepted |
| `uptime_monitor_response_header_duration_seconds` | Existing header/failure timing, converted to seconds |
| `uptime_monitor_check_duration_seconds` | Existing total check timing, converted to seconds |
| `uptime_monitor_tls_chain_expiry_timestamp_seconds` | Best verified path expiry Unix time, including its trust anchor; omitted when unavailable |
| `uptime_monitor_tls_expiry_timestamp_seconds` | Server leaf expiry Unix time, only when verified TLS was observed |
| `uptime_monitor_connection_reused` | 1 for the last observed reused connection, 0 for a new one; no sample when unknown |
| `uptime_monitor_http_version_info` | Value 1 with the observed HTTP `version`; omitted when no response version was observed |
| `uptime_monitor_tls_connection_info` | Value 1 with negotiated `version` and `cipher_suite`, only for a verified TLS response |
| `uptime_monitor_target_state` | One sample of value 1 with the current `state` label |
| `uptime_monitor_batch_completed_timestamp_seconds` | Batch network-completion Unix time, for detecting stale files |

Per-target metrics carry the sanitized `target` URL and a 1-based `check_index`
from input order. The index keeps series unique even for repeated targets or
URLs that differ only in removed query parameters. Reordering inputs changes
these series. State labels contain only existing result states. Query strings,
fragments, header/body expectations, response contents and error messages are
not exported. URL paths are retained, as in text/JSON output; choose target
paths suitable for exposure as monitoring labels.

This is a snapshot of check results, not an uptime percentage or a latency
histogram. Metric families are grouped with HELP/TYPE metadata. Label values
escape backslashes, double quotes and newlines. Samples have no explicit
scrape timestamps, so the output can be used with the Node Exporter textfile
collector. Configure Node Exporter with `--collector.textfile.directory` to
read the directory where you publish `.prom` files.

For a local demo, start the existing Python file server on port 8000 and run:

```sh
./uptime-monitor -prometheus http://127.0.0.1:8000/ http://127.0.0.1:8000/missing-page
# The success gauges are 1 and 0; HTTP statuses are 200 and 404; exit 1.
```

Use `-prometheus-file` to publish a snapshot directly instead of maintaining a
separate shell wrapper. It selects Prometheus format and writes no stdout:

```sh
./uptime-monitor -prometheus-file /var/lib/node_exporter/textfile_collector/uptime.prom \
  -summary -file targets.txt
```

The directory must already exist and be writable. The destination must end in
`.prom`; existing destinations must be regular files (symlinks and directories
are rejected). `-json` and `-prometheus` cannot be combined with this option.
Invalid configuration or a staging-file creation failure returns exit 2 before
any request is sent. Existing files are never opened for truncation.

The command stages output in a unique file in the destination directory whose
name does not end in `.prom`, so the collector ignores unfinished data. It
writes and syncs the content, sets mode 0644, closes the file, checks cancellation,
and renames it over the destination. On Unix this provides atomic replacement
on the same filesystem. Other operating systems have the guarantees of
[`os.Rename`](https://pkg.go.dev/os#Rename); Go does not promise atomic replacement
on Windows. A rename failure returns exit 2; the command does not delete the
old destination as a fallback. This is not a power-loss durability guarantee:
the directory itself is not synced. Use an operator-controlled directory.

Both passing checks (exit 0) and failed service checks (exit 1) replace the
snapshot: outages are valid monitoring data. Per-request timeouts are also
published as DOWN. Configuration, staging, write, sync, close, rename, or
summary-output failures keep the previous snapshot and return exit 2. SIGINT,
Unix SIGTERM, and parent-context cancellation keep the previous snapshot and
return 130. An expired batch `-deadline` also preserves the previous snapshot,
returning exit 1 with its incomplete batch summary when requested. Cancellation
is checked immediately before rename, which is the publication commit point.
Temporary files are removed on normal returns; a forced process kill or machine
failure can leave an ignored staging file. Concurrent invocations use different
staging files; the last successful rename wins, so avoid overlapping runs for
the same destination.

Published files contain sanitized monitoring data and are readable with mode
0644 on Unix; ownership and prior permission bits are not retained when replacing
a file. Credential/query redaction follows the stdout Prometheus mode. On
Windows the file inherits the directory's access-control policy.

For a local demo, keep the Python file server running on port 8000:

```sh
mkdir -p metrics
./uptime-monitor -prometheus-file metrics/uptime.prom http://127.0.0.1:8000/
# Exit 0; metrics/uptime.prom contains a passing snapshot; stdout is empty.
./uptime-monitor -prometheus-file metrics/uptime.prom http://127.0.0.1:8000/missing-page
# Exit 1; the snapshot is replaced with status 404 and success 0.
cat metrics/uptime.prom
```

On Windows use `.\uptime-monitor.exe`, create the directory first, and inspect
the snapshot with `Get-Content metrics/uptime.prom`. Tests cover initial creation,
replacement after an outage and recovery, canceled/expired batches, invalid
configuration, injected write/sync/rename failures, summary failures, staging
cleanup, and Unix symlink rejection.

For example, alert on `uptime_monitor_target_success == 0`; also monitor file
freshness with `time() - uptime_monitor_batch_completed_timestamp_seconds`.
Schedule the command separately and account for absent metrics if no successful
snapshot has been published yet. A stale file otherwise retains old results.

The implementation adds no dependencies and follows the official
[Prometheus exposition format](https://prometheus.io/docs/instrumenting/exposition_formats/)
and [Node Exporter textfile collector](https://github.com/prometheus/node_exporter#textfile-collector)
contracts. Tests cover units, unique series for duplicate targets, escaping,
output privacy, exit codes, cancellation and writer failures.

## Alert on failed checks and broken monitoring

The [monitoring example](https://github.com/cansevermurathann/uptime-monitor/blob/main/monitoring/README.md) includes seven tested Prometheus
alerts, a local scrape configuration and a runnable Node Exporter demo. It
separates persistent target failures from stale snapshots, missing snapshots
and exporter outages. Freshness is matched per exporter; short failures stay
pending instead of immediately firing. The CI workflow now validates the
configuration and executes thirty-one simulated-time rule-test scenarios with
checksum-verified Prometheus 3.16.0 `promtool`.

```sh
promtool check config monitoring/prometheus.yml
promtool test rules monitoring/alerts.test.yml
```


## Assert a JSON health value

Literal body checks can depend on whitespace or field formatting. Use a typed
JSON assertion to validate a health value independently of those details:

```sh
./uptime-monitor -expect-json '{"pointer":"/status","value":"healthy"}' -json http://127.0.0.1:8000/health.json
./uptime-monitor -expect-json '{"pointer":"/checks/0/ready","value":true}' http://127.0.0.1:8000/health.json
```

Each use of the flag accepts one JSON object with exactly two fields: a string `pointer`
and a JSON `value`. The pointer uses the string form of
[JSON Pointer (RFC 6901)](https://www.rfc-editor.org/rfc/rfc6901): an empty
pointer selects the whole document; `/` selects an empty object key; `~0`
and `~1` select literal `~` and `/` characters. Array indices are zero-based,
without signs or leading zeros. URI fragment pointers are not supported.
A missing member, out-of-range index or scalar traversal fails the assertion.

Values are compared by JSON type and content. Object field order and document
whitespace do not affect equality. Arrays remain ordered. Strings, booleans
and null remain distinct; a missing member is not null. Numbers retain their
original spelling to preserve large integers: `1`, `1.0` and `1e0` are distinct
for this assertion. It is not a numeric-tolerance comparison.

Only GET is supported. The response must be one complete valid UTF-8 JSON
document of at most 64 KiB, including trailing whitespace. The reader consumes
at most 65537 bytes to detect an oversized response; no oversized prefix can
pass. Duplicate object keys and nesting deeper than 128 levels are rejected
as mismatches. Parsing does not depend on the response Content-Type; combine
with `-expect-header 'Content-Type:application/json'` if that matters.

When evaluated, JSON output includes `json_matches: true` or `false`. A failed
assertion selects MISMATCH and exit 1. HTTP status failures still select DOWN;
request/body-read errors retain their existing error handling. Mismatches
precede latency/certificate warnings and work with text, JSON, summaries and
Prometheus success metrics. Without the flag the new field is omitted.
The option can be combined with `-expect-body` and header checks; all enabled
assertions must pass. The literal body check still searches only its original
64 KiB prefix, even when JSON checking is also enabled.

Invalid assertion configuration returns exit 2 before requests. Expected
values, response contents and JSON parser errors are not included in results
or configuration diagnostics. Command-line arguments may be visible to local
processes, so use non-secret health expectations.

For a local demo, create `health.json` containing the following formatted JSON
in your Python file-server directory and start the server on port 8000:

```json
{
  "checks": [{"ready": true}],
  "status": "healthy"
}
```

```sh
./uptime-monitor -expect-json '{"pointer":"/status","value":"healthy"}' -json http://127.0.0.1:8000/health.json
# UP, json_matches=true, exit 0
./uptime-monitor -expect-json '{"pointer":"/checks/0/ready","value":"true"}' -json http://127.0.0.1:8000/health.json
# MISMATCH: a boolean is not a string; exit 1
```

Local tests cover formatting, pointer escapes, types, exact integer values,
invalid/ambiguous documents, body-size boundaries, timeouts, privacy and
pre-request validation. Fuzz seeds also run with normal tests. To explore
parser inputs locally:

```sh
go test -run '^$' -fuzz FuzzJSONAssertions -fuzztime 10s -parallel 2
```


## Require several JSON health conditions

Repeat `-expect-json` to require every condition in the same response. This
allows independent dependency checks without comparing the entire JSON object
or making separate HTTP requests:

```sh
./uptime-monitor -json -expect-json '{"pointer":"/status","value":"healthy"}' -expect-json '{"pointer":"/dependencies/database/ready","value":true}' http://127.0.0.1:8000/health.json
```

For a local demo, serve this `health.json` with the existing Python file server:

```json
{
  "status": "healthy",
  "dependencies": {"database": {"ready": true}},
  "version": "demo"
}
```

The command exits 0 with `json_matches=true`. Change database readiness to
`false` and rerun: it exits 1 with MISMATCH, even though the status condition
still matches. Extra fields such as `version` do not affect selected values.

All repeated conditions are combined with AND. A matching last condition
cannot hide an earlier mismatch. Identical duplicates are allowed; conflicting
expectations for the same pointer cannot both pass. Every configuration is
validated before any requests, including earlier flags followed by a valid
one. Empty or malformed assertions cause exit 2, without printing their values.

The response body is read once with the existing 64 KiB limit (plus the single
oversize-detection byte), then decoded once. All compiled selectors evaluate
the same immutable document; concurrent targets keep independent documents.
No additional requests or body reads are made per assertion. `json_matches`
remains a single aggregate boolean, so text/JSON, summaries, Prometheus metrics
and the existing alert rules retain the same result schema and exit codes.
Single-assertion commands retain their previous behavior. Assertion details
and response values are not printed.

Local-server tests cover early/late mismatches, contradictory and identical
conditions, nested/root selectors, validation order, concurrency, output
privacy and the one-request-per-target contract. The body-read limit test
also exercises multiple assertions on a large response.


## Follow bounded same-origin redirects

A service may redirect a health path to its canonical URL. Opt in to following
that chain while keeping all requests on the original origin:

```sh
./uptime-monitor -max-redirects 2 -json http://127.0.0.1:8000/health
```

The default is 0 (no following); accepted values are 0 through 10. The limit
counts followed hops per target, independently for concurrent checks. For
example, a limit of 2 allows the initial request plus two redirected requests.
Cycles stop at the limit. Invalid limits return exit 2 before network traffic.

An origin is the HTTP(S) scheme, hostname and effective port. DNS hostname
case is ignored and omitted ports mean 80/443. A different host, subdomain,
port or scheme is not followed; this also blocks HTTPS-to-HTTP downgrade and
HTTP-to-HTTPS upgrades. To monitor an upgraded endpoint, configure its HTTPS
URL directly. Redirect URLs containing user credentials are also refused.
This policy applies at every hop, comparing against the original target.

A stopped chain retains its last redirect response/status, rather than turning
it into a transport error. The existing status policy then evaluates it: a
3xx is DOWN by default, while an explicit matching `-expect-status` may accept
it. Header, literal-body, JSON and server-certificate checks evaluate only the
last response. The output URL remains the sanitized original configured URL;
redirect destinations and Location headers are not printed.

Header latency now includes all followed requests up to the last response
headers. Total duration additionally includes the existing final body check
and close. The single per-target timeout covers the complete chain, rather
than restarting at each hop. Batch deadlines, cancellation and header-size
limits remain in force. GET and HEAD retain Go's standard redirect behavior.
No new output fields or dependencies are introduced.

For a local demo, create a directory next to the existing Python file server:

```sh
mkdir -p redirect-demo
python -m http.server 8000 --bind 127.0.0.1
```

In a second terminal, from the repository containing the built CLI:

```sh
./uptime-monitor -json http://127.0.0.1:8000/redirect-demo
# DOWN, status 301: the file server requires a trailing slash; exit 1
./uptime-monitor -max-redirects 1 -json http://127.0.0.1:8000/redirect-demo
# UP, status 200 after the same-origin redirect; exit 0
```

Local tests cover GET/HEAD chains, exact hop limits and loops, default ports,
host/port/scheme isolation, URL credentials, verified HTTPS downgrade blocking,
final-response assertions, timeout behavior and output privacy. The
implementation uses the standard library's
[`Client.CheckRedirect`](https://pkg.go.dev/net/http#Client) callback and
`ErrUseLastResponse` behavior.


## Monitor certificate renewal in Prometheus

HTTPS observations now export `uptime_monitor_tls_expiry_timestamp_seconds`
with the existing `target` and `check_index` labels. The value is the verified
server leaf certificate's expiry as Unix seconds. It is available independently
of the CLI's `-cert-expiry` policy, allowing renewal thresholds to live in
Prometheus while the CLI continues its normal availability checks.

```sh
./uptime-monitor -prometheus -ca-file local-ca.pem https://127.0.0.1:8443/health
```

For services using the [private-CA configuration](#trust-an-internal-https-certificate-authority),
use their CA bundle path and HTTPS port. A self-contained local HTTPS exercise
generates a temporary certificate and calls the CLI automatically:

```sh
go test -run TestPrometheusTLSExpiryFromVerifiedLocalServer -v
```
To show remaining days in a Prometheus query:

```promql
(uptime_monitor_tls_expiry_timestamp_seconds - time()) / 86400
```

Plain HTTP checks and TLS handshakes that fail verification emit no expiry
sample. A missing observation is not encoded as zero and must not be interpreted
as an expired certificate. Connection/TLS failures still have their existing
DOWN state. Certificate subjects, issuers, keys and response contents are not
exported. The timestamp describes the last verified leaf observation, not the
entire chain or a revocation check. With redirects, it belongs to the final
accepted response. Existing CLI flags, text/JSON output and exit codes are
unchanged.

The monitoring example adds `UptimeMonitorCertificateExpiring`: a warning when
expiry is at most seven days away for five continuous minutes. It requires a
fresh snapshot and a reachable exporter. The threshold is in PromQL, so it
works without setting `-cert-expiry` on the CLI. Treat snapshot-missing/stale
and exporter-down alarms separately; absent expiry data alone does not imply
healthy TLS. The expiry warning can coexist with a target-failure alert if a
CLI policy also fails the check.

Local tests verify exact timestamp values, optional omission and real trusted/
untrusted HTTPS observations. Simulated rule tests cover renewal, distant
expiry, absent observations, stale data and exporter outages. No certificate
or private key is checked into the repository.


## Detect future-dated monitoring snapshots

A timestamp in the future must not keep an old snapshot looking fresh. The
monitoring rules now accept a snapshot age only within **-60 through 300
seconds**, inclusive, when deciding whether target-failure and certificate
warnings can trust that observation. A snapshot up to 60 seconds ahead is
allowed to accommodate small clock differences.

`UptimeMonitorSnapshotFromFuture` warns when the batch completion timestamp
stays more than 60 seconds ahead of Prometheus for one minute, while Node
Exporter remains reachable. Target-failure and certificate alarms are
suppressed for that untrusted observation. Existing stale/missing snapshot and
exporter-outage rules retain their responsibilities. Once the timestamp is
trusted again, the normal target/certificate hold periods start again.

This detects an inconsistent timestamp; it cannot identify which host clock
is wrong. Keep both monitor and Prometheus clocks synchronized, and tune the
tolerance to your deployment. The CLI and exported metric schema are unchanged.

Run the simulated clock scenarios without changing your system clock:

```sh
promtool check config monitoring/prometheus.yml
promtool test rules monitoring/alerts.test.yml
```

Tests cover the exact 60-second tolerance, a 61-second offset, alarm hold time,
recovery and exporter outage. They also prove that a matching fresh-looking
future timestamp cannot enable target/certificate alarms until it is trusted.


## Shut down cleanly on Unix SIGTERM

Unix service managers and process supervisors can terminate a running batch
with SIGTERM. During the network phase, the CLI now treats SIGTERM as a
cancellation: active requests are canceled, completed results are retained,
queued targets receive cancellation results and output is written in input
order. `-summary` includes the canceled count as with Ctrl+C.

Both SIGTERM and Ctrl+C return the existing cancellation exit code **130**.
This is an application exit after reporting results, rather than the shell's
usual signal-derived 143 for an unhandled SIGTERM. Configuration/output errors
still return 2; deadline expiry still returns 1. Text, JSON and Prometheus
reporting use their existing canceled-result behavior.

Unix builds register SIGTERM and interrupt; other builds retain interrupt-only
handling using separate build-constrained source files. Handler registration
starts after input validation and TLS setup and is released when the batch
returns. This does not intercept early startup termination, unblock a stuck
output writer, handle SIGKILL or guarantee completion before a supervisor's
forced-kill deadline. When publishing metric files, retain the existing rule
of not replacing a snapshot on cancellation exit 130.

For a Unix local demo, run the CLI against a service that is slow to return
headers, then signal only that process from another terminal:

```sh
./uptime-monitor -timeout 60s -summary -json http://127.0.0.1:8000/slow &
monitor_pid=$!
# While the request is still running:
kill -TERM "$monitor_pid"
code=0
wait "$monitor_pid" || code=$?
printf 'exit=%s\n' "$code"
# Cancellation records and summary are emitted; exit=130.
```

For a self-contained automated demo, the Unix subprocess test starts two
blocked local HTTP checks, waits until both requests arrive, then sends a
native signal to the child only. It verifies JSON records, input order,
cancellation counts and exit 130 for SIGINT and SIGTERM. No startup sleeps or
signals to the test runner are used:

```sh
go test -run TestNativeShutdownSignalsCancelRequestsAndReportResults -v
```

The native signal test runs on Unix CI. Windows CI continues to validate its
own interrupt-only build, the context-based cancellation tests and executable
smoke test. This implementation uses standard-library
[`signal.NotifyContext`](https://pkg.go.dev/os/signal#NotifyContext).

## Check authenticated health endpoints

Use `-request-headers request-headers.local.json` for health endpoints requiring
Bearer authentication, an API key, or other request headers. The file is a
nonempty UTF-8 JSON object mapping HTTP field names to string values:

```json
{"Authorization":"Bearer demo-token","X-Api-Key":"demo-key"}
```

```sh
./uptime-monitor -request-headers request-headers.local.json -json \
  https://service.example/health https://service.example/ready
```

All targets in this invocation must share one origin: scheme, hostname, and
port. Different paths are allowed; omitted default ports and explicitly specified
default ports are equivalent. Mixed-origin batches return exit 2 before any
request. Run separate invocations with separate credential files for different
services. Same-origin redirects receive the headers when `-max-redirects` is
set; cross-origin redirects remain blocked. The transport checks the origin
again before adding headers, and clones each request to isolate concurrent checks.

The file is limited to 64 KiB. Invalid JSON, duplicate names (including
case-only differences), non-string values, invalid HTTP field names, and
control characters other than horizontal tabs return exit 2. Transport-owned
fields are rejected: `Host`, `Content-Length`, `Transfer-Encoding`, `Connection`,
`Trailer`, `Proxy-Authorization`, `Proxy-Connection`, `Keep-Alive`, `Upgrade`, and
`TE`. This option does not configure proxy authentication.

The file is read once before requests begin. Header values and file contents
are not included in text, JSON, Prometheus output, or configuration diagnostics.
The command line contains only the filename. The repository ignores the root
`request-headers.local.json`; keep real credentials out of version control and
restrict file access to the operator. Use HTTPS outside local demonstrations:
HTTP sends credentials unencrypted. Existing certificate validation, `-ca-file`,
mutual TLS, timeouts, response-header limits, and exit codes still apply.

### Local authentication demo

Build the CLI, then start this standard-library Python server in a second
terminal. The token below is a public demonstration value:

```sh
python - <<'PY'
from http.server import BaseHTTPRequestHandler, HTTPServer
class Health(BaseHTTPRequestHandler):
    def do_GET(self):
        authorized = self.headers.get("Authorization") == "Bearer demo-token"
        self.send_response(204 if authorized else 401)
        self.end_headers()
HTTPServer(("127.0.0.1", 8000), Health).serve_forever()
PY
```

From the repository root in the first terminal:

```sh
printf '%s\n' '{"Authorization":"Bearer demo-token"}' > request-headers.local.json
chmod 600 request-headers.local.json
./uptime-monitor http://127.0.0.1:8000/health
# DOWN, status 401; exit 1
./uptime-monitor -request-headers request-headers.local.json -json http://127.0.0.1:8000/health
# UP, status 204; exit 0, without the token in output
rm request-headers.local.json
```

These examples use a POSIX shell. On Windows, create the same JSON file in an
editor and use `.\uptime-monitor.exe` with the same options. Stop the demo
server with Ctrl+C. Automated tests use ephemeral local HTTP/TLS servers to
verify authentication, redirects, origin isolation, redaction, validation,
and trusted/untrusted certificates without external services.

The request wrapper follows the standard library's
[`Request.Clone`](https://pkg.go.dev/net/http#Request.Clone) contract and forwards
idle-connection cleanup to the underlying transport.

## Body assertions on compressed responses

`-expect-body` and `-expect-json` inspect decoded response content. Gzip works
both with Go's automatic `Accept-Encoding: gzip` negotiation and with an
explicit `Accept-Encoding` field in `-request-headers`. The latter disables
Go's automatic decoding, so the assertion reader handles a remaining single
`Content-Encoding: gzip` itself. Encoding names are case-insensitive; empty
encoding and `identity` use the body directly. This does not add a dependency.

The existing 64 KiB bound applies **after decompression**. Substring assertions
search only that prefix. JSON assertions read one additional decoded byte to
reject an oversized document as MISMATCH, even if its compressed size is small.
A small complete gzip response must pass its checksum; malformed/truncated gzip
or unsupported/stacked encodings report DOWN, retain the received HTTP status,
and return exit 1 with a generic body-read error. No response bytes or raw decoder
errors are printed. As with prefix inspection of uncompressed responses, the
CLI does not drain oversized streams or validate a checksum beyond the inspected
prefix. Header expectations observe the headers supplied by the transport:
Go's automatic decoding removes Content-Encoding; explicit negotiation retains it.

Without body assertions, the CLI still closes the response after headers and
does not decode or validate its body. Request timeout and batch cancellation
remain active while gzip headers and content are read; decompression is included
in `total_duration_ms`, not `duration_ms`.

For an explicit gzip check against a service that supports it, put this public
configuration in `request-headers.local.json`:

```json
{"Accept-Encoding":"gzip"}
```

```sh
./uptime-monitor -request-headers request-headers.local.json \
  -expect-json '{"pointer":"/status","value":"healthy"}' -json \
  http://127.0.0.1:8000/health
```

The regular Python file server demo does not supply this JSON health endpoint;
use the local gzip server below in a separate terminal:

```sh
python - <<'PY'
import gzip
from http.server import BaseHTTPRequestHandler, HTTPServer
class Health(BaseHTTPRequestHandler):
    def do_GET(self):
        body = gzip.compress(b'{"status":"healthy"}')
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Encoding", "gzip")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
HTTPServer(("127.0.0.1", 8000), Health).serve_forever()
PY
```

This follows the standard library's
[`Transport.DisableCompression`](https://pkg.go.dev/net/http#Transport) behavior
and [`gzip.Reader`](https://pkg.go.dev/compress/gzip#Reader) contract. Tests use
local servers for automatic/explicit negotiation, decoding errors, decoded size
boundaries, response privacy, header-only checks, and stalled gzip headers.

## Preserve exact Unicode in JSON checks

Strict JSON parsing rejects unpaired UTF-16 surrogate escapes in member names
and string values, including nested or otherwise unused fields. The same rule
applies to `-expect-json` configuration and the JSON `-request-headers` file.
Go's original JSON decoder silently replaces these escapes with U+FFFD (`�`);
the monitor validates their original spelling before decoding to avoid changing
an expected value or a credential. Invalid configuration returns exit 2 before
requests; an invalid response document produces MISMATCH and exit 1.

Valid pairs such as `"\ud83d\ude80"` still decode to `"🚀"`. Literal U+FFFD,
UTF-8 text (including Turkish), escaped quotes/backslashes, and the literal
string `"\\ud800"` remain valid. No Unicode normalization is performed. Raw
UTF-8 validity, duplicate-name rejection, document size, depth limits, and exact
number comparisons keep their existing behavior. Diagnostics omit supplied
configuration values and response/parser contents.

With the local Python file server running in the current directory:

```sh
printf '%s\n' '{"status":"\ud800"}' > unicode-health.json
./uptime-monitor -expect-json '{"pointer":"/status","value":"�"}' -json \
  http://127.0.0.1:8000/unicode-health.json
# MISMATCH, status 200, json_matches false, exit 1; no silent replacement match.
```

The stricter policy follows the interoperability concern in
[RFC 8259 section 8.2](https://www.rfc-editor.org/rfc/rfc8259#section-8.2) and the
ambiguity discussion in Go's [JSON API article](https://go.dev/blog/jsonv2)
(4 November 2026). The implementation uses only the standard library; the supported compiler
baseline is documented in the installation section. Tests cover response matching, validation before requests, privacy,
valid supplementary characters, and escaped literals. Two fuzz targets check
UTF-16 pair validity against `unicode/utf16` and round trips of valid UTF-8 strings:

```sh
go test -run '^$' -fuzz '^FuzzStrictJSONSurrogatePairs$' -fuzztime 5s -parallel 2
go test -run '^$' -fuzz '^FuzzStrictJSONStringRoundTrip$' -fuzztime 5s -parallel 2
```

## Bound the number of configured checks

`-max-targets` limits the combined number of target entries from positional
arguments and `-file` (including `-file -` for stdin). The default is 1000;
accepted values are 1–10000. This bounds the loaded URL list and buffered
results before workers start, independently of `-concurrency` (simultaneous
requests) and `-deadline` (network-phase duration).

File targets still precede positional targets and keep their input order.
Duplicate URLs each count as a check, so neither check ordinals nor Prometheus
series are silently deduplicated. Blank lines and comments consume no slots;
BOM and CRLF handling and the scanner's existing 64 KiB line limit are unchanged.
Positional targets reserve slots before reading file/stdin. If they already
exceed the budget, input is not opened or read. Otherwise the loader stops at
the first additional target above the remaining budget, returning exit 2 for
the entire batch, without requests, result output, or partial checks. The
previous `-prometheus-file` snapshot is kept on this configuration error.
Diagnostics do not echo rejected target URLs.

For a local demo, start the existing Python file server on port 8000, then:

```sh
printf '%s\n' http://127.0.0.1:8000/ http://127.0.0.1:8000/ http://127.0.0.1:8000/ > targets.txt
./uptime-monitor -max-targets 2 -file targets.txt
# Exit 2 before any requests: three entries exceed the budget.
./uptime-monitor -max-targets 3 -file targets.txt -summary
# Three UP results in input order; exit 0.
```

Increase the option explicitly for larger inventories within the supported
range. This is an entry-count bound, not an exact process-memory or total-input
byte limit. A producer sending only comments, or never closing stdin, can still
block input loading; request timeouts and network deadlines do not cover it.
The standard-library [`bufio.Scanner`](https://pkg.go.dev/bufio#Scanner) may
read ahead within its bounded buffer before an excess entry is found.
Tests cover combined file/stdin/argument boundaries, default overflow,
pre-request rejection, output-file preservation, ordering, and stopping early
without draining a long input stream.

## Inspect the negotiated TLS connection

Verified HTTPS observations now include `tls_version` (for example `TLS 1.3`)
and `tls_cipher_suite` (for example `TLS_AES_128_GCM_SHA256`) in JSON and quoted
fields in text output. The names come from Go's `crypto/tls` implementation.
They describe the connection actually negotiated, not every protocol or cipher
the server supports. With redirects, they describe the final accepted response.

```sh
./uptime-monitor -json -ca-file local-ca.pem https://localhost:8443/health
./uptime-monitor -prometheus -ca-file local-ca.pem https://localhost:8443/health
```

Use your operator-controlled HTTPS endpoint and CA bundle in these commands;
publicly trusted endpoints do not need `-ca-file`. The Prometheus stdout and
`-prometheus-file` modes export this optional info gauge:

```text
uptime_monitor_tls_connection_info{target="https://localhost:8443/health",check_index="1",version="TLS 1.3",cipher_suite="TLS_AES_128_GCM_SHA256"} 1
```

The sample is emitted only when a TLS response with a verified certificate
chain was observed. Plain HTTP and failed TLS verification omit the JSON fields
and metric sample rather than inventing a version, cipher, or zero. An HTTP
failure such as 503, or a subsequent body-read failure, still retains the
verified handshake observation. The information does not change UP/DOWN
classification, enforce a new TLS policy, or weaken certificate verification.
Existing expiry, latency, and content policies continue to determine the result.
Only the sanitized target and standard protocol/cipher names are exported;
certificate subjects, keys, and session secrets are not included.

For a self-contained local demonstration without external endpoints or stored
keys, run the local-server integration tests:

```sh
go test -run '^TestTLSNegotiationDetailsFromVerifiedConnections$' -v
```

The tests generate ephemeral certificates, force TLS 1.2 and TLS 1.3 separately,
and verify metadata for successful, HTTP-failing, and body-failing requests.
Additional tests cover text and textfile output, omission for unverified/plain
connections, duplicate target ordinals, label escaping, and writer failures.

This uses Go's [`tls.ConnectionState`](https://pkg.go.dev/crypto/tls#ConnectionState)
and standard name helpers, without external runtime dependencies. The observability
work was informed by the TLS-metadata addition in
[Blackbox Exporter 0.30.0](https://github.com/prometheus/blackbox_exporter/releases/tag/v0.30.0)
(5 December 2026); this CLI reports protocol and cipher rather than key-exchange
information.

## Require a minimum TLS protocol

Set `-min-tls-version 1.3` when a health check must not connect using TLS 1.2:

```sh
./uptime-monitor -min-tls-version 1.3 -json https://service.example/health
./uptime-monitor -min-tls-version 1.3 -ca-file local-ca.pem -prometheus \
  https://localhost:8443/health
```

The supported explicit values are `1.2` and `1.3`. Omitting the option (or using
an empty value) leaves Go's existing TLS defaults unchanged. A minimum is not
an exact-version check: `1.2` also permits TLS 1.3. It is applied to this
invocation's TLS client before negotiation, without changing global transport
settings, CA trust, client identity, or cipher settings.

An explicit minimum requires **every configured target to use HTTPS**. A mixed
HTTP/HTTPS batch or an unsupported value returns exit 2 before any requests,
result output, or snapshot replacement. An endpoint that cannot negotiate the
minimum fails its handshake and reports DOWN, status 0, and exit 1 with the
existing generic request-error behavior. No negotiated TLS metadata is invented
for a failed handshake. Such failures are real monitoring results and update a
`-prometheus-file` snapshot with success 0.

Certificate-chain and hostname verification remain mandatory. `-ca-file`,
`-client-cert`/`-client-key`, request headers, timeouts and redirect limits retain
their existing behavior; same-origin redirects cannot downgrade to HTTP. The
TLS settings are applied to Go's HTTP transport. Cipher selection continues
to use Go's defaults. This is not a scan of every protocol
or cipher the service offers.

For a self-contained local demonstration with generated certificates:

```sh
go test -run '^TestMinimumTLSVersionNegotiation$' -v
```

The demo exercises TLS 1.2-only and TLS 1.3-only servers with the default, 1.2,
and 1.3 minimums. Tests also verify mTLS/CA compatibility, untrusted-certificate
rejection, isolation from inherited transport settings, validation before any
network activity, and failure-snapshot publication. The implementation uses
[`tls.Config.MinVersion`](https://pkg.go.dev/crypto/tls#Config), with no new
runtime dependencies.

## Validate target hosts and ports before requests

Every target is checked before the batch starts, including entries from files,
stdin, and positional arguments. Explicit ports must be in **1–65535**. Port 0,
values above 65535, and an explicitly empty port such as `http://example.test:`
are configuration errors. Omitting the port still uses the scheme's default
(80 for HTTP, 443 for HTTPS). Leading zeros in an otherwise valid numeric port
are accepted without rewriting the configured URL.

IPv6 literals require brackets, for example `http://[::1]:8080/health`.
Bracketed hostnames/IPv4 addresses and unbracketed IPv6 literals are rejected.
IPv6 zone identifiers retain Go's URL spelling, for example
`http://[fe80::1%25eth0]:8080/health`. DNS names and ordinary IPv4 hosts keep
their existing behavior; this validation does not resolve DNS or prove that a
service is reachable.

An invalid authority rejects the **whole batch** with exit 2, no HTTP requests,
no result output, and no replacement of an existing `-prometheus-file`
snapshot. Diagnostics do not include the supplied URL or its query tokens.
Previously an out-of-range numeric port could pass URL parsing and become a
runtime DOWN result after other targets had already been checked.

For a local demonstration, keep the Python file server on port 8000 running:

```sh
./uptime-monitor http://127.0.0.1:8000/ http://127.0.0.1:99999/health
# Exit 2; neither target is requested.
```

The validator inspects parsed authority fields without changing the original
request target. A local-server regression test verifies that encoded path/query
bytes such as `%2f`, `%26`, `%25`, and `+` reach the server unchanged, while
reports still omit query strings and fragments. Tests also cover port bounds,
IPv6 zones, all three input sources, and preservation of previous snapshots.

The implementation uses Go's [`net/url`](https://pkg.go.dev/net/url) and
[`net/netip`](https://pkg.go.dev/net/netip) packages. Rejecting port 0 is an
operator-configuration policy consistent with its Reserved entry in the
[IANA port registry](https://www.iana.org/assignments/service-names-port-numbers).
Empty explicit ports are rejected as likely configuration mistakes even though
URL parsing can accept them; this is deliberately stricter than URL syntax.

## Keep parser fuzzing in continuous integration

The `Bounded parser fuzzing` job runs coverage-guided input mutation on every
push/PR handled by the existing Go checks workflow. Regular `go test` executes
the seed corpus; this separate Linux/Go 1.27 job goes further by generating
new inputs for these six targets:

| Fuzz target | Property checked |
| --- | --- |
| `FuzzJSONAssertions` | Bounded assertion parsing/evaluation does not panic |
| `FuzzStrictJSONSurrogatePairs` | UTF-16 pair validity and decoded characters |
| `FuzzStrictJSONStringRoundTrip` | Valid UTF-8 strings round-trip unchanged |
| `FuzzTargetAuthority` | Arbitrary parsed URLs do not panic, mutate, or admit unusable ports |
| `FuzzTargetPortRange` | DNS and IPv6 authorities accept exactly ports 1–65535 |
| `FuzzRequestHeaders` | Bounded configuration, fixed diagnostics, canonical JSON and HTTP wire round trips |

Each target gets a 10-second mutation budget and two workers. The job stops
at the first failure. Each invocation has a two-minute overall timeout and a
10-second failure-minimization budget; the whole job is capped at six minutes.
Compilation, corpus setup, and shutdown add time beyond the mutation budget.
The targets parse synthetic values only: they do not contact the supplied hosts
or use credentials. Arbitrary URL inputs are capped at 8 KiB. Existing seed
corpus tests still run on both Go versions and operating systems in the race
matrix. This short CI run is a regression gate, not exhaustive validation.

If Go emits a minimized reproducer under `testdata/fuzz/`, a failed run uploads
that directory as `fuzz-failures-<run-id>-<attempt>` for seven days. Successful
runs create no failure artifact. Build errors/timeouts may have no reproducer;
then only the job logs are available. The artifact action is pinned to a full
commit SHA, and the workflow retains read-only repository permissions.

Download a failure artifact from the workflow run, restore its target
directories under `testdata/fuzz/`, and run `go test ./...`. The failing input
then runs as a normal regression case. For a single input use the rerun command
printed by Go, such as `go test -run 'FuzzTargetAuthority/<input-hash>'`.
Fix the implementation, retain the reproducer in the repository, and verify
both normal tests and the relevant fuzz target before publishing the fix.

For the same local mutation budget as CI, run this command with each target
name from the table above:

```sh
go test -run '^$' -fuzz '^FuzzTargetAuthority$' -fuzztime 10s \
  -fuzzminimizetime 10s -parallel 2 -timeout 2m .
```

PowerShell users can run each `go test` command separately with one target name.
For longer local exploration, increase `-fuzztime` and the overall timeout.
This follows the official [Go fuzzing guide](https://go.dev/doc/security/fuzz/)
and [artifact upload contract](https://github.com/actions/upload-artifact).

### Alerting on an earlier chain expiry

The [monitoring rules](https://github.com/cansevermurathann/uptime-monitor/blob/main/monitoring/README.md#earlier-intermediate-or-root-expiry)
include `UptimeMonitorCertificateChainExpiring`. It warns when the observed
verified chain limit is within seven days and strictly earlier than the leaf
limit, sustained for five minutes with a fresh snapshot and reachable
exporter. It works without `-cert-chain-expiry`. Matching includes
`check_index`, preserving independent checks when query redaction produces
identical target labels. Equal leaf/chain limits use the existing leaf alert;
missing TLS observations cannot invent an expiry warning. See the monitoring
guide for renewal steps, freshness gates and simulated-time tests.

## Choose environment or direct proxy routing

An HTTP proxy can change the network path and the response a health check
observes. Use `-proxy-mode direct` when the monitor should contact the
configured service without an application-level forward proxy:

```sh
./uptime-monitor -proxy-mode direct -json -timeout 2s https://example.com/health
```

The default, `-proxy-mode environment`, preserves Go's standard transport
behavior: `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` (or their lowercase
equivalents) control proxy selection. Proxy environment variables are read
by Go's process-wide cached proxy resolver; set them **before launching**
the executable. Go's environment resolver bypasses localhost and loopback
addresses. HTTP checks can use an HTTP forward proxy; HTTPS checks normally
use CONNECT through the configured proxy. `ALL_PROXY` is not supported by
Go's `ProxyFromEnvironment`.

`direct` sets the invocation-owned transport's proxy callback to nil. It
bypasses both HTTP and HTTPS proxy environment settings without changing
process environment variables or the shared default transport. This applies
to every check and permitted same-origin redirect in the invocation. It
does not bypass network firewalls, VPN routing or transparent proxies.

Both modes retain TLS certificate verification, custom CA/mTLS settings,
redirect restrictions, request timeouts and all response assertions. A
service inaccessible by the selected route produces a failed check (exit
1), rather than falling back to another route. An unknown or empty mode
is a configuration error (exit 2) before target-file reads or network work.
`-version` retains its existing behavior of bypassing check configuration.

When comparing paths, launch separate checks with otherwise identical
configuration. An HTTP proxy's own response can satisfy ordinary status
checks; use the existing content-type and JSON assertions to verify the
service response. Direct routing may be unavailable in a network requiring
a corporate proxy. Choose the appropriate mode for that environment.

Do not put proxy credentials on the command line. Where needed, configure
them through your deployment's protected environment or secret mechanism.
Neither mode adds proxy URLs or credentials to result metadata. Existing
query/fragment redaction and generic request-error diagnostics still apply;
URL paths remain visible. An HTTP forward proxy necessarily sees the HTTP
request; `-request-headers` origin restrictions do not hide it from that
proxy. This option does not add a proxy-authentication header file.

Tests run fresh child processes to isolate Go's environment cache, using
local HTTP/TLS target servers and a local HTTP proxy. Synthetic public
hostnames are mapped to local listeners by a test-only dialer, and all
unexpected dial addresses are rejected. The tests cover default/explicit
environment routing, `NO_PROXY`, direct HTTP/HTTPS, rejected CONNECT,
retained TLS trust checks, credential redaction, validation before network
work and isolation of the shared transport. No public service is contacted.

Reference: [Go ProxyFromEnvironment](https://pkg.go.dev/net/http#ProxyFromEnvironment).

## Time to the first observed response byte

JSON now includes optional `first_byte_ms`; text output includes
`first_byte=<duration>`. Prometheus output and atomic `.prom` snapshots expose
`uptime_monitor_first_response_byte_duration_seconds` with the same `target`
and `check_index` labels as the existing duration metrics. No flag is needed:

```sh
./uptime-monitor -json -proxy-mode direct -timeout 2s http://127.0.0.1:8000/
./uptime-monitor -prometheus -timeout 2s https://example.com/health
```

This duration starts when a worker begins the check, before request creation.
It ends at the earliest observed `httptrace.GotFirstResponseByte` hook, which
reports that the first byte of response **headers** is available. It includes
DNS, connection acquisition, TLS and waiting for that response byte, when
those steps occur. It excludes waiting in the worker queue. It is not a
measurement of server CPU time, nor of the first body byte.

Compare it with `duration_ms` (all final response headers or request failure)
and `total_duration_ms` (also includes any configured body assertion). A
small first-byte value followed by a much larger header duration suggests
time was spent after the response began; it does not by itself locate the
problem in a server, proxy or network. Existing latency policies still use
their original header/total durations; this observation adds no new policy.

The first byte can belong to a 1xx informational response or to an earlier
redirect/retry attempt. The measurement deliberately retains the **earliest
byte across the whole check**, while status/protocol describe the final
accepted response and connection reuse describes the last acquisition. A
fast redirect or 103 Early Hints must not be interpreted as a fast final
response. Headers/body assertions and the final duration remain necessary.
For HTTPS through a proxy, the hook describes the target HTTP response
exchange, not a separately timed CONNECT handshake.

The observation is omitted when no hook was recorded by the time `Client.Do`
returns: for example, a pre-request cancellation, a connection/TLS failure
before HTTP response headers, or a custom transport with no trace hooks.
Absence is unknown, not zero. A real observed zero duration is retained.
When an error follows the first response byte, including a body-read failure
or a later redirect failure, the observation can remain present on a DOWN
result. It is a copied snapshot; later hooks cannot mutate published output.

The hook preserves existing caller trace callbacks and uses per-check
synchronization, since Go permits overlapping and late trace callbacks.
No response headers, peer addresses or raw error strings are stored. Query
and fragment redaction is unchanged; URL paths remain visible. Tests cover
HTTP/1.1 partial headers and 103 responses with channel coordination, HTTP/2,
redirect/error retention, absent observations, concurrent snapshots, all
output modes and redacted duplicate targets.

Reference: [Go HTTP client trace hooks](https://pkg.go.dev/net/http/httptrace#ClientTrace).

## Explain all failed observed policies

A result can fail more than one check: for example, an HTTP 503 response may
also contain the wrong media type, an unhealthy JSON value and exceed the
latency budget. JSON now includes an optional `failure_reasons` array, and
text output includes `failure_reasons=status,response_headers,json` (the
actual list depends on enabled policies and observed results). No flag is
needed. Passing results omit the field.

```sh
./uptime-monitor -json -timeout 2s -expect-content-type application/json \
  -expect-json '{"pointer":"/status","value":"healthy"}' \
  -max-total-latency 500ms https://example.com/health
```

The fixed reason vocabulary, in stable output order:

| Reason | Meaning |
| --- | --- |
| `request` | A request or assertion-body read failed; see the existing `error_kind` for its sanitized category |
| `status` | The observed status failed the default 2xx rule or the configured explicit status set |
| `http_version` | The observed protocol failed `-expect-http-version` |
| `response_headers` | At least one exact header or content-type assertion failed |
| `body` | The configured body substring was absent from the inspected prefix |
| `json` | At least one configured JSON assertion failed, including invalid/oversized JSON |
| `response_header_latency` | Header duration exceeded `-max-latency` |
| `total_latency` | Total duration exceeded `-max-total-latency` |
| `certificate_expiry` | The observed leaf expires at or within the configured warning window |
| `certificate_chain_expiry` | The observed verified chain limit is at or within the configured warning window |

When no request/body-read error occurred, the array reports all failed
policies with available observations, including lower-priority problems
previously hidden by the selected state. It does not include expected values,
response content, secret headers, JSON pointers or raw errors. Individual
header/JSON assertion names are deliberately not reported. Disabled policies
and missing optional observations do not invent reasons. Header and total
latency limits remain strictly greater-than comparisons; expiry windows
remain inclusive.

The primary state and exit code retain their original precedence:
request/status failure gives DOWN; then assertion mismatch, SLOW and
EXPIRING. If a request or body read failed, only `request` is reported,
because remaining observations can be incomplete. In that case use
`error_kind` to distinguish cancellation, deadline, TLS, DNS and network
failures. A reason list is a diagnosis of the current check, not incident
history, and multiple reasons do not produce multiple failed-check counts.

Prometheus output and `.prom` snapshots add one gauge sample with value 1
per failed reason, using the existing redacted target and one-based index:

```text
uptime_monitor_check_failure{target="https://example.com/health",check_index="1",reason="status"} 1
uptime_monitor_check_failure{target="https://example.com/health",check_index="1",reason="json"} 1
```

No failure samples are emitted for UP results. Missing samples are not a
substitute for the existing success/freshness metrics. The reason label uses
only the fixed allowlist above, avoiding arbitrary response/error labels and
keeping cardinality bounded. Duplicate internal reasons cannot emit duplicate
series. Existing monitoring rules continue to use primary success/state
metrics; no alert threshold changes with this addition.

Tests exercise simultaneous failures, every precedence category, exact
boundaries, re-evaluation without slice aliasing, request/body cancellation
behavior, output privacy, local HTTP responses, all output modes, duplicate
reason filtering and metric writer failures.

Reference: [Prometheus label naming and cardinality](https://prometheus.io/docs/practices/naming/#labels).

### Check actual metric output with Prometheus

The [monitoring validation guide](https://github.com/cansevermurathann/uptime-monitor/blob/main/monitoring/README.md#validate-metrics-emitted-by-the-executable)
describes a mandatory CI contract test using checksum-verified promtool. It
builds the CLI, exercises eight local HTTP/TLS scenarios and validates real
stdout and snapshot metrics with `promtool check metrics`. A corrupt-metric
negative control verifies that the parser rejects invalid input. Local Go
tests can skip this external check when promtool is absent; CI requires it
and disables test-result caching for the check. This adds no runtime
dependency to downloaded CLI packages.

## Fuzz request-header configuration without filesystem access

`-request-headers` can carry authentication values, so parser diagnostics must
not echo inputs. Validation now lives in `parseRequestHeaders`, a pure
byte-to-header parser used by the existing file loader. File reads remain
bounded to 64 KiB plus one overflow-detection byte, and the parser enforces
the same 64 KiB budget itself. Exact-boundary tests verify that file and
in-memory parsing agree. CLI options, accepted configuration and generic
error messages remain unchanged.

`FuzzRequestHeaders` mutates synthetic JSON configurations, including Unicode
escapes, duplicate/case-colliding fields, reserved headers, control characters,
wrong JSON types and trailing data. Accepted headers must remain within the
budget, contain one value per canonical field and exclude reserved fields.
They are serialized by Go's standard HTTP request writer and parsed back by
its request parser, independently checking the wire representation. HTTP's
normal space/tab trimming is accounted for. Canonical JSON must also preserve
accepted headers when its encoding fits the byte budget.

Rejected input must return no partial header map and only one of the fixed
existing diagnostic messages. Test failures do not print configuration values.
The fuzz target creates no files and makes no network requests; use synthetic
values only, because Go can save mutated inputs in its local fuzz cache or a
failing corpus. Never seed fuzz tests with real credentials.

```sh
go test -run '^$' -fuzz '^FuzzRequestHeaders$' -fuzztime 10s \
  -fuzzminimizetime 10s -parallel 2 -timeout 2m .
```

The existing CI fuzz job now includes this sixth target, with the same
10-second per-target budget and failing-corpus retention. Ordinary Go/race
tests execute its seeds on both supported compilers and operating systems.
The existing local-server tests still check validation before requests and
one-origin credential handling. Fuzzing supplements those tests; it is not
a proof that no parser defect remains.

Reference: [Go native fuzzing](https://go.dev/doc/security/fuzz/).

## Validate configuration before contacting services

Use `-validate-config` with the flags and target inventory intended for a
normal check. It runs the existing configuration validation, reads target
files/stdin and request-header configuration, and loads local CA/client
certificate files. It does not resolve target names, connect to a proxy or
service, send HTTP requests, perform a TLS handshake or write a snapshot.

```sh
./uptime-monitor -validate-config -file targets.txt -timeout 2s
# {"valid":true,"target_count":3}
```

The count above is an example: it reflects your actual combined inventory.
File/stdin targets precede argument targets as usual. Blank/comment lines
are excluded and duplicate targets each count once per occurrence. The
maximum-target budget and all existing option restrictions remain enforced.

For a local example with no reachable server required:

```sh
./uptime-monitor -validate-config -proxy-mode direct http://127.0.0.1:1/health
# {"valid":true,"target_count":1}
```

This succeeds even though that service may be offline: configuration validity
is distinct from availability. Run the same command without `-validate-config`
to perform actual checks. The report contains only `valid` and `target_count`,
not URLs, origins, assertions, headers, key material or file contents. Existing
configuration-error diagnostics are unchanged.

The mode always writes one JSON validation report to stdout. Normal
`-json`, `-prometheus` and `-summary` rendering is suppressed; conflicting
output flags are still rejected. You can validate an existing snapshot
invocation simply by adding `-validate-config`. When `-prometheus-file` is
present, it checks the `.prom` extension, whether an existing destination is
a regular file, and whether the parent exists and is a directory. No staging
file is created and an existing snapshot is not touched. These read-only path
checks are shared with normal snapshot preparation.

A successful path check cannot establish write/rename permissions or prevent
the filesystem from changing before the later check invocation. Similarly,
loading local TLS material does not verify a remote certificate, prove that
a service accepts a client certificate, or validate proxy connectivity.
Latency, certificate-expiry and response assertions are parsed but require
real responses to evaluate. Readable target/configuration files remain needed
on the machine where validation runs.

Exit 0 means configuration validation passed. Invalid configuration, a path
check failure or an output-write error returns 2; this mode does not return
1 for an unavailable service. `-version` retains precedence and prints build
provenance without loading check configuration. No check metrics or network
summary are produced.

Tests instrument the transport dialer to detect attempted network use,
exercise file/stdin inventories, existing/new snapshot paths, TLS/header
validation, invalid options, credential-origin constraints and report-write
errors. A normal-mode control still contacts a local TLS server, proving the
validation branch does not disable later health checks.

The separate validate-then-run workflow follows the same operational pattern
as [Prometheus configuration checks](https://prometheus.io/docs/prometheus/latest/command-line/promtool/#promtool-check-config).


## Server cooldown hints

A final HTTP **429 Too Many Requests** or **503 Service Unavailable** response
can advise a cooldown using `Retry-After`. The monitor observes this hint without
changing success policies, exit codes, or request counts. For example,
`-expect-status 503` can report UP and still expose a hint. Headers on intermediate
redirects and other final status codes are ignored. A hint already observed is
retained if a later response-body assertion encounters a read error.

- JSON: optional integer `retry_after_seconds` (a valid zero is preserved).
- Text: optional `retry_after=12s` beside the response observations.
- Prometheus stdout and atomic snapshots: optional gauge
  `uptime_monitor_retry_after_seconds{target="...",check_index="1"} 12`.

The value must be one unambiguous field: nonnegative decimal seconds within
signed 64-bit range, or an HTTP date accepted by Go's `http.ParseTime`.
Only surrounding HTTP whitespace (space/tab) is trimmed. Duplicate fields,
comma-joined values, negatives, fractions, overflow and invalid dates are omitted;
missing or invalid hints are never invented as zero. HTTP dates contain a comma
and are parsed whole. Dates use the client's wall clock at response observation,
round positive subsecond waits upward to whole seconds, and clamp elapsed dates
to zero. Clock skew can affect date-based hints. Distant dates are converted using
Unix seconds rather than `time.Duration` to avoid its much smaller range.

This is untrusted advisory metadata, not a promise of recovery or an automatic
retry schedule. A downstream scheduler should apply its own limits before using
it. The raw header is never stored in results or metric labels. Existing target
query/fragment redaction and stable check indexes also apply to this metric.
The tool does not sleep, retry, or issue additional requests for a cooldown hint.

Local demo, first terminal (Python standard library only):

```sh
python - <<'PYDEMO'
from http.server import BaseHTTPRequestHandler, HTTPServer
class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(503)
        self.send_header("Retry-After", "12")
        self.end_headers()
HTTPServer(("127.0.0.1", 8000), Handler).serve_forever()
PYDEMO
```

Second terminal:

```sh
./uptime-monitor -proxy-mode direct -json http://127.0.0.1:8000/health
# One request, status 503, DOWN, retry_after_seconds: 12; exit 1.
./uptime-monitor -proxy-mode direct -prometheus http://127.0.0.1:8000/health
# One separate check; retry-after gauge 12; exit 1.
```

References: [RFC 9110 Retry-After](https://www.rfc-editor.org/rfc/rfc9110.html#name-retry-after)
and [RFC 6585 HTTP 429](https://www.rfc-editor.org/rfc/rfc6585.html#section-4).


## JUnit XML for CI

Use `-junit` to write one UTF-8 XML document to stdout after the request phase.
It contains a `testsuites` root and one `testsuite` named `uptime-monitor`, with
one `testcase` per configured target, in merged input order. Each case has
`classname="uptime-monitor"` and a name such as
`check 1: http://127.0.0.1:8000/health`. The one-based ordinal keeps duplicate
redacted URLs distinct for CI tools that discard duplicate test names.

```sh
./uptime-monitor -junit -summary -timeout 2s -file targets.txt > health-report.xml
```

**Outcomes:** UP has no failure element. DOWN, MISMATCH, SLOW and EXPIRING each
produce a `failure`, with the state as its type/message and fixed observations
such as `state=DOWN status=503 failure_reasons=status` as element text. Request
errors include the generic `error_kind`. Simultaneous failed policies are kept
in their established order. Canceled checks are failures, not passing or skipped
tests. The XML report never overrides the command's outcome: exits remain 0
(all UP), 1 (failed checks/deadline), 2 (configuration or output error), and 130
(interruption). A canceled batch still emits available per-target outcomes.

**Timing:** case `time` values are total check durations in seconds (six decimal
places), including enabled body assertions and excluding worker queueing. Suite
and root `time` are the sum of those durations, not elapsed batch wall time;
parallel checks can make that sum larger than elapsed time. Suite counts include
all targets; `errors` and `skipped` are zero because every non-UP check is
represented consistently as a failure.

**Output and privacy:** `-junit` is mutually exclusive with `-json`, `-prometheus`
and `-prometheus-file`. Invalid combinations exit 2 before HTTP requests, with
no XML. `-summary` remains on stderr. `-validate-config -junit` retains the
validation command's JSON count report and makes no service requests; `-version`
retains its existing precedence. URL queries and fragments are removed; paths
remain visible. XML metacharacters are escaped by Go's standard XML encoder.
Response bodies, response/request headers, assertion values and raw errors are
not included. Review visible paths before uploading a report.

Shell redirection creates or truncates `health-report.xml` before the command
runs. This stdout mode does not atomically publish a file or preserve an old
report after invalid configuration or a broken output stream. Upload only a
report generated by the current command; an output write failure returns 2.

### Local demo

Start the standard-library demo from the README:

```sh
python -m http.server 8000 --bind 127.0.0.1
```

Then, in another terminal:

```sh
./uptime-monitor -junit -proxy-mode direct -summary \
  http://127.0.0.1:8000/ http://127.0.0.1:8000/missing > health-report.xml
# Exit 1; XML has two cases and one failure (HTTP 404). Summary is on stderr.
python -c "import xml.etree.ElementTree as E; s=E.parse('health-report.xml').find('testsuite'); print(s.attrib)"
```

### CI report consumption

The following job fragment assumes the CLI was built/downloaded and `targets.txt`
contains your intended service endpoints. A CI job must retain the CLI's nonzero
exit to fail on unhealthy services. For GitLab, configure report upload even on
failed checks:

```yaml
health-check:
  script:
    - ./uptime-monitor -junit -file targets.txt > health-report.xml
  artifacts:
    when: always
    paths:
      - health-report.xml
    reports:
      junit: health-report.xml
```

GitHub Actions can keep `health-report.xml` as an artifact with an upload step
using `if: always()`; displaying a test-report UI requires a separately selected
JUnit consumer. The CLI itself neither uploads reports nor grants CI write
permissions. The repository CI runs `scripts/test_junit.py` against actual Linux
and Windows executables and parses their XML using Python's independent
`xml.etree.ElementTree`, checking mixed/healthy outcomes, stable names, redaction
and process exits. Go tests also cover XML escaping, all failure states, canceled
batches and output stream errors. Live GitLab ingestion is not exercised here.

Reference: [GitLab's documented JUnit subset and report setup](https://docs.gitlab.com/ci/testing/unit_test_reports/).


## TLS key exchange observations

A TLS version and cipher suite alone do not identify the key exchange selected
for a connection. The monitor now observes Go's `tls.ConnectionState.CurveID`
from the final accepted HTTP response and exposes its standard-library name:

- JSON: optional `"tls_key_exchange":"X25519MLKEM768"`.
- Text: optional `tls_key_exchange="X25519MLKEM768"` beside TLS metadata.
- Prometheus stdout and completed `.prom` snapshots: info gauge
  `uptime_monitor_tls_key_exchange_info{target="https://localhost:8443/health",check_index="1",key_exchange="X25519MLKEM768"} 1`.

The group is reported only for a completed handshake with a verified certificate
chain and a nonzero group identifier. Plain HTTP, untrusted certificates,
pre-response errors, canceled checks without an accepted response, and a zero
identifier omit the JSON field, text detail and metric sample. A zero can mean
legacy RSA key exchange or unavailable group information; it is not translated
into a made-up group. Unknown future nonzero identifiers retain Go's bounded
numeric fallback name. Queries/fragments remain redacted; input ordinals keep
identical redacted URLs distinct. No peer names, keys, certificate subjects or
raw errors become new labels.

This describes the selected connection, not all groups supported by the server.
A hybrid group observation is not a post-quantum certificate-authentication or
compliance assessment. Reused connections reflect their original negotiation.
The observation is retained on HTTP errors and later body-read failures, because
the TLS connection was already verified. It does not change status/body/latency
policies, exit codes, JUnit outcomes, request counts, or any client preferences.
No new flags are required, and production `CurvePreferences` remains unset.

### Run and interpret locally

Using the existing trusted local HTTPS setup from the TLS guide:

```sh
./uptime-monitor -proxy-mode direct -ca-file ca.pem -json https://localhost:8443/health
./uptime-monitor -proxy-mode direct -ca-file ca.pem -prometheus https://localhost:8443/health
```

The value depends on both peers' supported groups and runtime policy; do not
expect every TLS 1.3 server to negotiate a hybrid group. To reproduce both
classical and hybrid observations without public endpoints, run the included
local-server tests:

```sh
go test -race -run '^TestTLSKeyExchangeRealNegotiationAndOutputModes$' -v .
```

They restrict only local test servers to P-384 with TLS 1.2/1.3 or
X25519MLKEM768 with TLS 1.3, compare against the server's independently observed
negotiation, and exercise JSON, text, Prometheus and snapshots with duplicate
redacted targets. Healthy, HTTP 503 and truncated-body responses are covered.
Other tests cover missing/unverified state and output errors. The Prometheus
CI contract additionally runs the actual compiled CLI against a hybrid TLS
server and validates the emitted info sample using pinned `promtool`.

### Research context (18 December 2026)

This feature was informed by the Go team's
[17 December 2026 TLS transition update](https://go.dev/blog/go-256ecc-pqc)
and Blackbox Exporter's
[5 December 2026 v0.30.0 key-exchange metric](https://github.com/prometheus/blackbox_exporter/releases/tag/v0.30.0).
The project already builds with the supported Go 1.27.5 and 1.26.12 patches
released on 8 December; no dependency or toolchain change was needed.
See [`crypto/tls.ConnectionState`](https://pkg.go.dev/crypto/tls#ConnectionState)
for the observation API. This implementation uses only Go's standard library.


## Require response headers to be absent

Use repeatable `-expect-header-absent NAME` to require a field to be absent from
the final accepted response's **initial header section**. For example, if your
public health endpoint is intended to avoid session creation and debug output:

```sh
./uptime-monitor -expect-header-absent Set-Cookie -expect-header-absent X-Debug \
  -expect-content-type application/json -json https://example.com/health
```

This is an operator-selected endpoint contract, not a universal rule that
cookies or debug headers are wrong on every service. The checker reports the
observation; it does not change server configuration or remove headers.

- Names use HTTP field-name syntax and compare case-insensitively. Whitespace,
  colons/values, control characters and non-ASCII names are invalid. Repeated
  case variants are deduplicated. An empty field value still counts as present,
  as does any value among repeated fields.
- All exact `-expect-header`, media-type `-expect-content-type` and absence
  assertions must pass. Requiring the same field to be present and absent is
  rejected as configuration error 2 before requests. Validation also applies
  during `-validate-config`, which still makes no service requests.
- `Content-Encoding`, `Content-Length`, `Transfer-Encoding` and `Trailer` are
  intentionally unsupported by this option. Go's HTTP transport can transform,
  remove or represent these fields outside the header map. Their absence cannot
  be proved reliably from this view; they fail configuration validation instead
  of producing a potentially false passing result.
- Checks support GET and HEAD, HTTP/1.1 and HTTP/2. They inspect only the response
  accepted under the configured redirect policy. Intermediate redirect headers,
  informational responses and body trailer fields are outside this contract.
  A missing observation after a connection error/cancellation is not fabricated
  as `headers_match:true`. Response headers are observed before body assertions.

On a passing response JSON includes `headers_match:true`; a forbidden field
produces `headers_match:false`, state MISMATCH (unless an earlier policy has
priority), exit 1 and fixed failure reason `response_headers`. HTTP 503 plus a
forbidden field keeps DOWN and reports both `status` and `response_headers`.
Existing text, summaries, Prometheus stdout/snapshots and JUnit all share these
policy outcomes. No new metric family or labels are introduced. Cookie values,
header names/values supplied by the operator, and raw server fields are not
copied into results or failure details. Existing visible URL paths and query/
fragment redaction still apply.

### Local demo

First terminal (Python standard library):

```sh
python - <<'PYDEMO'
from http.server import BaseHTTPRequestHandler, HTTPServer
class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(204)
        if self.path == "/cookie":
            self.send_header("Set-Cookie", "demo_session=example; HttpOnly")
        self.end_headers()
HTTPServer(("127.0.0.1", 8000), Handler).serve_forever()
PYDEMO
```

Second terminal:

```sh
./uptime-monitor -proxy-mode direct -expect-header-absent Set-Cookie -json \
  http://127.0.0.1:8000/clean http://127.0.0.1:8000/cookie
# UP then MISMATCH; headers_match true then false; exit 1, no cookie value.
```

For CI, replace `-json` with `-junit` and redirect stdout to a `.xml` report.
The monitor's normal nonzero exit still fails an unhealthy job. Go tests cover
empty/repeated fields, mixed-case names, contradictory/unsupported configuration,
GET/HEAD, HTTP/2, redirect/trailer scope, privacy and combined policies. The CI
also executes actual Linux and Windows binaries with a cookie response and
parses their failing JUnit report independently using Python. Pinned `promtool`
validates actual CLI exposition for the HTTP/2 absence-policy failure.

References: [RFC 9110 field names](https://www.rfc-editor.org/rfc/rfc9110.html#name-field-names)
and [Go HTTP response representation](https://pkg.go.dev/net/http#Response).

## Require a no-store response directive

Health endpoints should expose their intended caching policy so a deployment can
catch a missing directive. Check the final response with:

```sh
./uptime-monitor -expect-no-store -expect-content-type application/json \
  -expect-json '{"pointer":"/status","value":"healthy"}' -json https://example.com/health
```

`-expect-no-store` requires a **valueless** `no-store` directive in
`Cache-Control`, using the directive syntax from
[RFC 9111 sections 5.2 and 5.2.2.5](https://www.rfc-editor.org/rfc/rfc9111.html#section-5.2.2.5).
It works for GET and HEAD. Directive names are case-insensitive; order, spaces,
tabs and repeated field lines do not affect matching. Empty list members are
ignored. Valid token or quoted-string arguments on other directives are allowed,
including quoted commas and escaped quotes. Optional spaces/tabs around `=`
are tolerated.

Examples:

| Final Cache-Control | Result |
| --- | --- |
| `private, No-StOrE` | Pass |
| Two field lines: `private` and `no-store` | Pass |
| `no-cache` or `max-age=0` | Fail: no required directive |
| `extension="private,no-store"` | Fail: quoted text is not a directive |
| `no-store=true` | Fail: no-store has an argument |
| `no-store, extension=` | Fail: malformed syntax |

Missing headers, malformed directives or malformed quoted strings fail
conservatively. Duplicate valueless `no-store` directives are accepted.
This option checks the presence and syntax of the required directive; it does
not implement every cache directive's semantics, measure cache behavior, prove
freshness, or guarantee that intermediaries honor the policy. It sends no extra
request header and performs no cache-busting request or automatic retry.

The verdict contributes to `headers_match` and the existing `response_headers`
failure reason. A successful HTTP status with a failed assertion is `MISMATCH`
(exit 1); other policies still apply, and raw header values are never reported.
Only final response headers count, including when bounded same-origin redirects
are enabled. Intermediate responses and trailers cannot satisfy the assertion.
Combining it with `-expect-header-absent Cache-Control` is rejected before any
network request or snapshot write. Exact header expectations remain conjunctive.
`-validate-config` checks configuration only and never fetches headers.

### Local no-store demo

Run this standard-library Python server in another terminal:

```sh
python - <<'PY'
from http.server import BaseHTTPRequestHandler, HTTPServer

class Health(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Cache-Control", "private, no-store" if self.path == "/ready"
                         else 'extension="no-store"')
        self.end_headers()
        self.wfile.write(b'{"status":"healthy"}')

HTTPServer(("127.0.0.1", 8000), Health).serve_forever()
PY
```

Then run:

```sh
./uptime-monitor -proxy-mode direct -expect-no-store -json \
  http://127.0.0.1:8000/ready http://127.0.0.1:8000/missing
# /ready: UP. /missing: MISMATCH, response_headers. Process exits 1.
```


## Observe followed redirects without exposing destinations

With `-max-redirects` enabled, a final response may be reached through an
unexpected chain. The monitor reports the number of **followed** redirect hops:

```sh
./uptime-monitor -proxy-mode direct -max-redirects 3 -json https://example.com/health
# Example fields after two followed hops: "status":200,"redirect_count":2
```

- JSON uses `redirect_count`; terminal output uses `redirect_count=N`.
- Prometheus output and atomic snapshots use the gauge
  `uptime_monitor_redirects_followed{target="...",check_index="..."} N`.
  Labels remain the original redacted target and input ordinal.
- A final HTTP response without a followed hop reports zero, including a 3xx
  response whose next hop was blocked by the origin or redirect-budget policy.
  The unvisited destination is never counted.
- Request errors (including a timeout after earlier redirects) and cancellation
  omit the count because there is no accepted final response chain to report.
  An observed count remains available if reading the final response body later
  fails. Incomplete internal response fixtures are also omitted.
- The number describes application-level redirects, not retries, DNS lookups,
  TCP connections, informational 1xx responses or an uptime percentage.
- GET, HEAD, HTTP/1 and HTTP/2 use the same definition. The existing same-origin
  policy and maximum of ten followed hops remain enforced per target.
  Counts never change pass/fail state or exit codes.

The count is reconstructed from Go's documented
[`Response.Request` and `Request.Response` links](https://pkg.go.dev/net/http#Request).
Traversal is bounded; no shared client callback or global counter is mutated.
Intermediate URLs, Location values and redirected query strings are not copied
to any output. JUnit remains a service-test verdict report.

### Local redirect-count demo

Start a loopback server in a separate terminal:

```sh
python - <<'PY'
from http.server import BaseHTTPRequestHandler, HTTPServer

class Health(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/start":
            self.send_response(302)
            self.send_header("Location", "/middle")
        elif self.path == "/middle":
            self.send_response(307)
            self.send_header("Location", "/ready")
        else:
            self.send_response(204)
        self.end_headers()

HTTPServer(("127.0.0.1", 8000), Health).serve_forever()
PY
```

Then compare an allowed chain with a limited one:

```sh
./uptime-monitor -proxy-mode direct -max-redirects 2 -json http://127.0.0.1:8000/start
# UP, status 204, redirect_count 2, exit 0.
./uptime-monitor -proxy-mode direct -max-redirects 1 -json http://127.0.0.1:8000/start
# DOWN, status 307, redirect_count 1, exit 1.
```

Tests cover zero, repeated targets with independent budgets, all five redirect
status codes, the ten-hop boundary, malformed/cyclic fixture chains, GET/HEAD,
HTTP/2, cross-origin blocking, timeouts, cancellation, body errors and output
privacy. The dedicated CI Prometheus job also executes a real CLI against a
local redirect and validates the resulting metric with pinned `promtool`.

## Observe the server-reported response age

A successful health response can carry cache metadata. JSON now includes
`response_age_seconds`, terminal output includes `response_age=Ns`, and
Prometheus output/atomic snapshots include
`uptime_monitor_response_age_seconds{target="...",check_index="..."} N`
when the final response contains a valid, unambiguous `Age` field.

```sh
./uptime-monitor -json https://example.com/health
# With Age: 120, the result includes "response_age_seconds":120.
```

The value is the sender's estimate of seconds since generation or validation,
as described in [RFC 9111 section 5.1](https://www.rfc-editor.org/rfc/rfc9111.html#section-5.1).
It is an observation, not a freshness assertion or a calculation using Date,
Expires or Cache-Control. A zero age does not prove that the origin was
contacted; missing age does not prove that caching was bypassed. Existing
status/content policies and exit codes remain unchanged, including for 3xx/5xx
responses. The monitor does not send cache-busting headers, retry or wait.

Parsing rules:

- Accept exactly one field value containing ASCII decimal digits; trim HTTP
  spaces/tabs at the edges. Zero and leading zeros are valid.
- Saturate at **2147483648 seconds (2^31)** using bounded arithmetic, following
  the delta-seconds overflow strategy in RFC 9111 section 1.2.2. Larger values
  mean at least that much age; the reported number is deliberately capped.
  All remaining characters are still validated after reaching the cap.
- Omit missing, empty, signed, fractional, quoted, malformed or comma-merged
  values. Repeated fields (even identical ones) are omitted conservatively;
  this is stricter than RFC 9111's first-member advice for ambiguous Age lists.
- Unknown observations are absent, not fabricated as zero. Raw field values
  are never printed. Only final response headers count, not intermediate
  redirects or trailers. Metadata already received remains available after a
  later body-read failure; request failures and cancellation have no Age.
- GET/HEAD and HTTP/1/HTTP/2 share the same contract. No new CLI flag or
  dependency is required. JUnit continues to report service verdicts.

### Local response-age demo

Start a standard-library Python server in another terminal:

```sh
python - <<'PY'
from http.server import BaseHTTPRequestHandler, HTTPServer

class Health(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(204)
        if self.path == "/aged":
            self.send_header("Age", "120")
        elif self.path == "/unknown":
            self.send_header("Age", "not-a-number")
        self.end_headers()

HTTPServer(("127.0.0.1", 8000), Health).serve_forever()
PY
```

Then compare a known age and an unknown one:

```sh
./uptime-monitor -proxy-mode direct -json http://127.0.0.1:8000/aged http://127.0.0.1:8000/unknown
# Both are UP (exit 0); only /aged has response_age_seconds: 120.
./uptime-monitor -proxy-mode direct -prometheus http://127.0.0.1:8000/aged
# uptime_monitor_response_age_seconds{...} 120
```

Tests cover grammar, zero/leading zeros, large-number saturation, malformed
suffixes after saturation, duplicate fields, concurrency, output privacy,
GET/HEAD, HTTP/2, redirect/trailer scope, cancellation and body-read failures.
The dedicated promtool CI contract executes the actual CLI against valid and
invalid Age responses and validates its metric exposition independently.

## Verify a delivered executable without rebuilding

A separate Python harness executes the selected existing CLI directly, using
an argument list and subprocess deadlines. It never invokes Go or substitutes
a newly built binary. Its seven loopback fixtures check:

- Zero, absent, invalid and repeated Age values; unknown age stays omitted.
- A two-hop chain whose final Age differs from the intermediate response.
- A no-store directive versus misleading quoted text containing that word.
- A service failure with valid metadata, with the expected state and exit 1.
- Duplicate redacted targets with stable per-input identities.
- GET and HEAD across JSON, text, Prometheus, snapshot and JUnit outputs.
- Configuration validation and conflicting policies without service requests or
  overwriting the previous snapshot.

The test also counts requests to catch extra retries and verifies that query,
header and redirect fixture markers never appear in results or diagnostics.
It checks selected Prometheus samples; the separate pinned promtool CI job
continues to validate complete exposition syntax. It does not emulate every
HTTP server or claim full protocol coverage; the existing Go HTTP/TLS, fuzz,
race and policy suites remain complementary.

From a repository checkout with **Python 3.10+**, select the actual extracted
executable (no Go installation is needed for these commands):

```sh
python3 -m unittest discover -s scripts -p 'test_http_contract_gate.py' -v
python3 scripts/check_http_contract.py --binary /path/to/unpacked/uptime-monitor/uptime-monitor
# Also verify provenance against a chosen 40-character commit SHA:
python3 scripts/check_http_contract.py --binary /path/to/uptime-monitor --expected-revision COMMIT_SHA
```

On Windows, use `python` and the extracted `uptime-monitor.exe` path. The existing
`scripts/Test-WindowsPackage.ps1` validator now requires Python 3.10+ in PATH as
well as PowerShell. It verifies archive checksums and Windows build provenance,
then calls the harness on that exact extracted executable before removing its
temporary directory. Python is only a validation dependency; the CLI remains
a standalone executable.

CI exercises the harness on Go 1.26.12/1.27.5 Linux and Windows builds, on the
checksummed Linux package before upload, and on the downloaded checksummed
Windows artifact. No test service is reachable beyond loopback. A failed
scenario, missing field, unexpected request or wrong exit fails CI. Seven
negative-control tests reject missing zero ages, null unknown ages, boolean
integers, wrong counts/order/verdicts, nonfinite timings, duplicate JSON keys,
mixed output, leaked markers and missing metric samples. Checks use explicit
exceptions so Python's optimization mode cannot disable them.

Implementation references: Python's
[`subprocess.run`](https://docs.python.org/3/library/subprocess.html#subprocess.run)
and [threaded loopback server](https://docs.python.org/3/library/http.server.html#http.server.ThreadingHTTPServer).
