# Run Uptime Monitor in a Linux container

The Dockerfile builds a static Go executable in an SDK stage, then copies it
and the CA certificate bundle into a `scratch` runtime. The final image has
no shell or SDK and defaults to UID/GID **65532:65532**. It runs checks once;
use your existing scheduler to repeat them.

## Build and run

Docker with Linux-container support is required. Go is installed only inside
the builder; the host does not need a Go SDK.

```sh
docker build -t uptime-monitor .
docker run --rm --read-only --cap-drop=ALL --security-opt=no-new-privileges uptime-monitor -version
docker run --rm --read-only --cap-drop=ALL --security-opt=no-new-privileges uptime-monitor \
  -proxy-mode direct -json -timeout 2s https://example.com/
```

Running the image with no arguments displays help. Passing arguments replaces
the default `-help` command. The CLI's usual exit codes apply: 0 passed, 1 a
failed check, 2 configuration/output error, 130 canceled. Docker itself can
return other codes for daemon, image or container-launch errors.

`127.0.0.1` inside a normal container refers to that container. Use an address
reachable from its network. Docker Desktop provides `host.docker.internal`
for host services; on Linux Docker Engine, configure a host-gateway mapping
if needed. A host service bound only to loopback may not accept traffic on a
bridge/gateway address. The repository's integration script uses Linux host
networking solely to contact its temporary loopback HTTP/TLS fixtures.

## Configuration and output

Pass normal flags after the image name. Mount files read-only rather than
copying credentials, client keys or local configuration into an image:

```sh
docker run --rm --read-only --cap-drop=ALL --security-opt=no-new-privileges \
  --mount "type=bind,src=$(pwd)/targets.txt,dst=/config/targets.txt,readonly" \
  uptime-monitor -validate-config -file /config/targets.txt
```

This mount example uses a POSIX shell and an existing file. Mounted files must
be readable by the configured container UID; use appropriate ownership or
ACLs for secret files. Custom CA and mTLS files use the same mount pattern and
existing CLI flags. Ordinary HTTPS uses the CA bundle copied from the pinned
builder image; certificate verification remains enabled.

Prometheus stdout needs no writable container directory. `-prometheus-file`
requires an explicitly writable mount whose permissions allow UID 65532 (or
your chosen `--user`) to create and rename files. The read-only root filesystem
is deliberately not a snapshot destination. Existing snapshot and output
error semantics still apply. No ports are published because the CLI is an
outgoing HTTP client, not a listening service.

The `.dockerignore` starts by excluding everything, then permits only the
Dockerfile, root module file and production root Go sources. Test files, Git
metadata, local credential files and generated packages are excluded from
the build context. The final stage copies only the executable and CA bundle.

## Version and source identity

The Go 1.27.5 builder is pinned by an official image index SHA-256 digest,
resolved on December 16, 2026. Review and refresh both compiler version and
image digest together when upgrading. `--pull` does not change content pinned
by digest.

Git metadata is excluded from the context, so the Docker build uses
`-buildvcs=false`. `-version` reports the actual compiler/OS/architecture and
omits unknown revision/modified fields. It does not claim a clean Git build.
CI labels its tested image with `org.opencontainers.image.revision` set to
the checked-out commit. That label identifies the image's CI source input;
it is separate from binary-embedded VCS metadata. Ordinary local builds have
no revision label unless you supply one with `docker build --label`.

This workflow builds and tests the image in GitHub Actions. You can download
the tested image as an archive from a successful workflow run without
rebuilding it or installing Go. See the download instructions below. Native
packages remain separate workflow artifacts.

## Validate the actual image

The `Build and exercise non-root container` job builds the Dockerfile, exports
the runtime filesystem, and checks that the executable/CA bundle are present
and the SDK, source directory and shell are absent. It checks the configured
user and CI revision label, then executes the image with a read-only root,
all capabilities dropped and `no-new-privileges`.

Real container invocations cover default help, compiler/version output,
network-disabled configuration validation, configuration exit 2, HTTP success
and failure with exit 1, Prometheus output, rejected self-signed TLS and a
successful custom-CA mount. Fixtures and certificates are local/temporary;
health checks do not depend on public endpoint availability. Pulling the
builder image requires registry access.

Finally, CI extracts the exact executable from the image and scans it using
the pinned govulncheck version already used by the project. These checks run
on Linux amd64. They do not establish behavior on every container runtime or
architecture, and a clean scan is not proof of absence of vulnerabilities.

To run the same integration script on a Linux host with Docker, Python 3 and
OpenSSL, use a full source commit SHA for the label:

```sh
python3 scripts/test_container.py --revision "$(git rev-parse HEAD)"
```

The image is named `uptime-monitor:container-test` by default. The script leaves
the built image available for inspection and removes its temporary stopped
container and local fixtures. `--binary-out` optionally writes the exported
executable to a new file; CI uses that path for its binary scan.

Sources: [Docker multi-stage builds](https://docs.docker.com/build/building/multi-stage/)
and [scratch base images](https://docs.docker.com/build/building/base-images/#create-a-minimal-base-image-using-scratch).

## Download a tested image without rebuilding

Open a successful [Go checks workflow run](https://github.com/cansevermurathann/uptime-monitor/actions/workflows/tests.yml)
and choose the artifact named `uptime-monitor-container-<full-source-commit>`.
It is separate from the native Linux/Windows package artifact. Artifacts are
retained for seven days and GitHub may require sign-in. Extract its ZIP into
a folder containing exactly these two files:

- `uptime-monitor_linux_amd64_docker.tar.gz`
- `SHA256SUMS`

From that folder on a host with Linux-container Docker support (POSIX shell):

```sh
sha256sum --check SHA256SUMS
docker load --input uptime-monitor_linux_amd64_docker.tar.gz
```

The loaded tag is `uptime-monitor:<full-source-commit>`, matching the workflow
source SHA and the image's OCI revision label. Use that exact tag from the
load output with the existing `docker run` examples. This avoids replacing a
local `latest` tag. The archive contains the image already exercised by CI,
not source requiring a build. It contains only the Linux amd64 image.

For PowerShell, compare `Get-FileHash -Algorithm SHA256` for the archive with
the digest in `SHA256SUMS` before running the same `docker load` command. The
repository's strict verifier is also available if Python 3 is installed:

```sh
python3 scripts/container_artifact.py /path/to/extracted-artifact
```

It accepts only the expected archive/manifest pair, rejects symlink or
nonregular entries, and streams the archive through SHA-256. Manifest content
cannot select another filename. Checksums detect corruption; they do not
replace obtaining the artifact from a trusted repository/workflow. No
container-registry push or Docker Hub account is needed to load this archive.

The archive is produced **after** container execution and binary vulnerability
checks pass. A second CI job downloads that exact artifact on another runner.
It first appends bytes to a temporary copy and verifies rejection, then loads
the original through the checksum gate. The Dockerfile is moved out of the
checkout before this test, so source rebuilding cannot substitute for loading
the archive. The loaded image repeats the full non-root/read-only HTTP/TLS,
validation, version and exit-code tests, including source-label verification.

On Linux, the same downloaded-image integration check can be run with:

```sh
python3 scripts/test_container.py --revision FULL_SOURCE_COMMIT \
  --image uptime-monitor:FULL_SOURCE_COMMIT \
  --artifact-directory /path/to/extracted-artifact
```

Replace `FULL_SOURCE_COMMIT` with the full 40-character workflow source SHA.
This mode verifies before invoking Docker and has no build fallback. Docker,
Python 3 and OpenSSL are required for its temporary local test servers; merely
loading and running the image needs only Docker. The native package checker
and Docker archive checker are independent, and their checksums/manifests
should be kept in separate artifact folders.
