# Tested alerts for Uptime Monitor

These examples turn the CLI's Prometheus snapshot into actionable alarms.
They assume Node Exporter exposes the textfile on `127.0.0.1:9100` and
Prometheus scrapes it as job **`uptime-node`**. Change both the scrape config
and rule selectors when using a different job name. Multiple exporters are
supported: freshness and reachability are joined on `job, instance`, so a
healthy exporter cannot mask a missing snapshot on another exporter.

| Alert | Condition | Hold time |
| --- | --- | --- |
| `UptimeMonitorTargetFailed` | A configured check fails while the snapshot is fresh and the exporter is reachable | 2 minutes |
| `UptimeMonitorSnapshotStale` | The latest snapshot is older than 300 seconds and the exporter is reachable | 1 minute |
| `UptimeMonitorSnapshotMissing` | The exporter is reachable but has no snapshot completion metric | 1 minute |
| `UptimeMonitorCertificateExpiring` | Verified leaf expires within 7 days, with a fresh snapshot and reachable exporter | 5 minutes |
| `UptimeMonitorCertificateChainExpiring` | Verified chain expires within 7 days **before** the leaf, with a fresh snapshot and reachable exporter | 5 minutes |
| `UptimeMonitorSnapshotFromFuture` | Completion timestamp is over 60 seconds ahead of Prometheus and exporter is reachable | 1 minute |
| `UptimeMonitorExporterDown` | Prometheus cannot scrape the configured exporter | 1 minute |

Target failure includes any non-UP result: DOWN, SLOW, MISMATCH or EXPIRING.
It retains `target` and `check_index` labels. Old target failures are suppressed
when the snapshot becomes stale; diagnose the data pipeline instead. Exporter
outages suppress target/stale/missing alarms, leaving the exporter alarm.
These are current-state alerts, not historical uptime or an SLO calculation.

The configuration evaluates every 30 seconds. A snapshot from 60 seconds in the future through exactly 300 seconds
old is considered fresh; staleness starts at the first evaluation above that value.
The hold time starts at that evaluation. In production, scrape/evaluation
alignment adds up to their configured intervals. Refresh snapshots at least
once a minute, using the atomic publication example in the main README.
An exit code of 1 still represents a valid snapshot and must be published.

## Validate locally

Install the official Prometheus 3.16.0 distribution (published November 5,
2026), which includes `promtool`, then run from the repository root:

```sh
promtool check config monitoring/prometheus.yml
promtool check rules monitoring/alerts.yml
promtool test rules monitoring/alerts.test.yml
```

The rule tests run simulated time, without live servers or sleeps. Thirty-one
scenarios check healthy data, persistent and brief failures, recovery, exact
freshness/hold boundaries, missing files per instance, scrape outages, job
isolation, removed metrics, certificate renewal, absent TLS observations and clock offsets. CI verifies the same tests using a pinned
promtool archive and SHA-256 checksum. The CLI remains standard-library-only.

## Local demo

Build the CLI and start the Python server described in the main README. With
Node Exporter and Prometheus installed, use separate terminals for the
following commands (POSIX shell examples):

```sh
mkdir -p /tmp/uptime-textfiles
node_exporter --web.listen-address=127.0.0.1:9100 --collector.textfile.directory=/tmp/uptime-textfiles
```

```sh
prometheus --config.file=monitoring/prometheus.yml --web.listen-address=127.0.0.1:9090 --storage.tsdb.path=/tmp/uptime-prometheus
```

Publish one passing target and one missing page, refreshing every 60 seconds.
The temporary filename does not end in `.prom`, and renaming happens in the
same directory to avoid partially scraped files:

```sh
while :; do
  tmp="$(mktemp /tmp/uptime-textfiles/.uptime.XXXXXX)" || exit 2
  code=0
  ./uptime-monitor -prometheus http://127.0.0.1:8000/ http://127.0.0.1:8000/missing-page > "$tmp" || code=$?
  case "$code" in
    0|1) chmod 644 "$tmp" && mv "$tmp" /tmp/uptime-textfiles/uptime.prom || { rm -f "$tmp"; exit 2; } ;;
    *) rm -f "$tmp"; exit "$code" ;;
  esac
  sleep 60
done
```

Open `http://127.0.0.1:9090/alerts`. The failing target becomes pending and
then firing after two minutes of fresh failed checks. Restart the loop with
only the passing URL to resolve it. Stop refreshing to exercise the stale
snapshot alarm. Remove `/tmp/uptime-textfiles/uptime.prom` to exercise the
missing alarm, or stop Node Exporter to exercise the exporter alarm. Stop
commands with Ctrl+C and use paths/ports appropriate for your machine.

These commands are a manual demo, not an installed background service.
Prometheus displays alert state; sending notifications requires your own
Alertmanager receiver configuration, which this example does not install.

The rules detect absence only for exporters still in the scrape target list.
They cannot infer a removed target or a missing individual check from a
snapshot that otherwise exists. Keep Prometheus and monitor clocks aligned;
the completion metric is a Unix timestamp produced by the monitor host.

## Sources

- [Prometheus rule unit testing](https://prometheus.io/docs/prometheus/latest/configuration/unit_testing_rules/)
- [Node Exporter textfile collector](https://github.com/prometheus/node_exporter#textfile-collector)
- [Prometheus 3.16.0 release](https://github.com/prometheus/prometheus/releases/tag/v3.16.0)


## Certificate renewal

`UptimeMonitorCertificateExpiring` uses the exported leaf expiry timestamp,
not the CLI's success gauge. It can warn while a check is still UP and does not
require `-cert-expiry`. Its seven-day boundary is inclusive; the condition must
hold for five minutes with fresh snapshots and a reachable exporter. Renewing
the certificate resolves the warning on the next observed renewed certificate
and rule evaluation. Repeated checks use new TLS observations per invocation.

Plain HTTP or failed TLS handshakes do not produce an expiry sample. The rule
therefore cannot infer expiry from failed verification or missing metrics;
monitor the existing failure/data-pipeline alarms as well. This observes the
server leaf certificate in this rule. Customize the threshold/hold time for your
renewal cadence, and keep the monitor and Prometheus clocks aligned.


## Future timestamps and clock recovery

The freshness gate has two bounds: `-60 <= time() - completion <= 300` seconds.
Previously a future completion value passed the upper bound indefinitely.
The lower bound prevents target/certificate warnings from treating such data
as current. `UptimeMonitorSnapshotFromFuture` provides a separate warning for
an offset greater than 60 seconds lasting one minute on a reachable exporter.

A 60-second future offset is tolerated; 61 seconds is not. After resynchronizing
the clocks or publishing a trustworthy timestamp, the warning resolves and the
normal target/certificate alert hold times begin again. The rules do not
modify timestamps or system clocks and cannot determine which clock is wrong.
Investigate the monitor host, Prometheus host and any file-generation pipeline.
All checks remain scoped per `job, instance`; exporter outages suppress the
future-timestamp warning as they do other snapshot-based alarms.

The `alerts.test.yml` scenarios reproduce tolerance, sustained offset and
recovery using simulated time. Validate them with `promtool test rules` rather
than changing a host's actual clock to exercise the example.

## Earlier intermediate or root expiry

`UptimeMonitorCertificateChainExpiring` covers a different renewal failure: the
server leaf can be valid for a month while an intermediate or trust anchor in
the verified path expires tomorrow. The rule uses the existing chain expiry
metric (the latest expiry limit among the paths actually verified by Go),
including trust anchors. It does not recompute paths in Prometheus.

The seven-day threshold is inclusive and must hold for five minutes. This
warning is independent of `-cert-chain-expiry` and of the CLI's success state.
It requires the chain expiry to be **strictly earlier** than the leaf expiry;
when they are equal, the existing leaf warning handles the renewal without a
duplicate chain warning. If both limits are within seven days and the chain
is earlier, both warnings may fire because both require attention.

The comparison matches `job, instance, target, check_index`, so checks whose
redacted URLs are identical do not borrow another check's leaf observation.
Both metrics must exist. Old monitor versions without the chain metric, HTTP
checks and failed TLS verification cannot produce this alert. A missing metric
is not evidence of a healthy certificate; keep failure and pipeline alerts.
Freshness, clock tolerance and exporter reachability use the same gates as
the leaf rule. Renewal of the limiting path clears the alert on evaluation;
if the condition returns, its five-minute hold starts again.

The tests cover earlier chain expiry, renewal, leaf deduplication, duplicate
redacted targets, per-exporter isolation, stale or missing snapshots, exporter
outage, clock tolerance, absent TLS observations, job isolation and the exact
seven-day boundary. No live certificate or elapsed wall-clock wait is needed.

To investigate a warning, inspect `tls_chain_expires_at` and `tls_expires_at`
from `./uptime-monitor -json https://your-service.example/health`, review the
server's intermediate bundle and the monitor's configured trust roots, then
renew the limiting certificate or deploy an appropriate valid chain. Recheck
from the same monitor host and refresh its snapshot. This alert predicts
expiry of observed verified paths; it cannot predict revocation, future trust
store changes or paths a different client will choose.

## Validate metrics emitted by the executable

The CI monitoring job also runs `TestPrometheusExpositionWithPromtool`. It
builds the real CLI, checks local HTTP/HTTPS services, and feeds the produced
stdout or `.prom` snapshot to `promtool check metrics` with default linting
enabled. This checks the wire format with Prometheus's parser/linter in
addition to the existing Go renderer tests and simulated-time alert tests.

Eight CLI scenarios cover successful duplicate/redacted targets, HTTP
failure, JSON mismatch, latency policy, same-origin redirect, HTTP/2 with
verified TLS and both expiry reasons, untrusted TLS without fabricated
observations, and a completed snapshot containing a failed check. Each case
also checks the CLI exit code and relevant metric samples; stderr summaries
must stay out of the exposition. A malformed-metric negative control must
be rejected before valid outputs are accepted. All servers and generated
certificates are local and temporary. No public service is contacted.

Install the same checksum-verified Prometheus 3.16.0 `promtool` used by CI and
put it on PATH. Then run from the repository root (POSIX shell):

```sh
UPTIME_REQUIRE_PROMTOOL=1 go test -count=1 -timeout 60s \
  -run '^TestPrometheusExpositionWithPromtool$' -v .
```

In PowerShell, set `$env:UPTIME_REQUIRE_PROMTOOL = '1'` before the `go test`
command. The Go SDK is needed to build the temporary executable; the CLI
itself still has no external runtime dependencies.

Without promtool, the ordinary local Go suite skips this optional external
contract test. CI explicitly sets `UPTIME_REQUIRE_PROMTOOL=1`, so missing or
unusable tooling fails the job. `-count=1` prevents cached test results from
replacing a fresh external-tool run. This validates syntax and lint rules,
not a running Prometheus ingestion pipeline or an Alertmanager notification.

Reference: [promtool check metrics](https://prometheus.io/docs/prometheus/latest/command-line/promtool/#promtool-check-metrics).
