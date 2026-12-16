"""Build and verify the Linux container using only local HTTP/TLS services."""
import argparse
import contextlib
import http.server
import io
import json
import pathlib
import re
import ssl
import subprocess
import tarfile
import tempfile
import threading

from container_artifact import verify_archive


def run(args, expected=0, include_stderr=False, **kwargs):
    result = subprocess.run(args, capture_output=True, timeout=300, **kwargs)
    if result.returncode != expected:
        raise RuntimeError(
            f"command {args[0]} exited {result.returncode}, expected {expected}: "
            f"{result.stderr.decode(errors='replace')}"
        )
    return result.stdout + result.stderr if include_stderr else result.stdout


class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(204 if self.path == "/ok" else 503)
        self.end_headers()

    def log_message(self, *_):
        pass


@contextlib.contextmanager
def server(context=None):
    httpd = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    if context:
        httpd.socket = context.wrap_socket(httpd.socket, server_side=True)
    thread = threading.Thread(target=httpd.serve_forever, daemon=True)
    thread.start()
    try:
        yield f"{'https' if context else 'http'}://127.0.0.1:{httpd.server_port}"
    finally:
        httpd.shutdown()
        httpd.server_close()
        thread.join(timeout=5)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--image", help="image tag; archive mode uses the full source revision")
    parser.add_argument("--revision", required=True)
    parser.add_argument("--binary-out", type=pathlib.Path)
    parser.add_argument("--artifact-directory", type=pathlib.Path, help="verify and load an archive instead of building")
    args = parser.parse_args()
    if not re.fullmatch(r"[0-9a-f]{40}", args.revision):
        parser.error("revision must be a complete Git commit SHA")
    archive_tag = f"uptime-monitor:{args.revision}"
    if args.image is None:
        args.image = archive_tag if args.artifact_directory else "uptime-monitor:container-test"
    if args.artifact_directory and args.image != archive_tag:
        parser.error("artifact image tag must match the full source revision")
    root = pathlib.Path(__file__).resolve().parents[1]
    if args.artifact_directory:
        # Verification must complete before Docker sees archive bytes. This
        # branch intentionally has no source-build fallback.
        archive = verify_archive(args.artifact_directory)
        run(["docker", "load", "--input", str(archive)])
    else:
        run([
            "docker", "build", "--pull", "--tag", args.image,
            "--label", f"org.opencontainers.image.revision={args.revision}", str(root),
        ])
    config = json.loads(run(["docker", "image", "inspect", args.image]))[0]["Config"]
    assert config["User"] == "65532:65532", "image must default to non-root"
    assert config["Entrypoint"] == ["/uptime-monitor"]
    assert config["Labels"]["org.opencontainers.image.revision"] == args.revision

    container = run(["docker", "create", args.image]).decode().strip()
    try:
        exported = run(["docker", "export", container])
    finally:
        run(["docker", "rm", container])
    with tarfile.open(fileobj=io.BytesIO(exported)) as archive:
        names = {m.name.lstrip("./") for m in archive.getmembers()}
        assert "uptime-monitor" in names
        assert "etc/ssl/certs/ca-certificates.crt" in names
        assert not any(n == "src" or n.startswith("src/") or n.startswith("usr/local/go") for n in names)
        assert "bin/sh" not in names, "scratch runtime must not contain a shell"
        binary = archive.extractfile("uptime-monitor").read()
        assert binary.startswith(b"\x7fELF"), "container executable is not ELF"
        ca_bundle = archive.extractfile("etc/ssl/certs/ca-certificates.crt").read()
        assert b"-----BEGIN CERTIFICATE-----" in ca_bundle
    if args.binary_out:
        with args.binary_out.open("xb") as destination:
            destination.write(binary)

    def cli(arguments, expected=0, network="none", mounts=(), include_stderr=False):
        command = [
            "docker", "run", "--rm", "--read-only", "--cap-drop=ALL",
            "--security-opt=no-new-privileges", "--network", network,
        ]
        for source, target in mounts:
            command += ["--mount", f"type=bind,src={source},dst={target},readonly"]
        command += [args.image, *arguments]
        return run(command, expected, include_stderr=include_stderr)

    assert b"validate-config" in cli([], include_stderr=True), "default help did not run"
    version = json.loads(cli(["-version"]))
    assert version["name"] == "uptime-monitor"
    assert version["os"] == "linux" and version["arch"] == "amd64"
    assert version["go_version"] == "go1.27.5"
    assert "revision" not in version and "modified" not in version
    report = json.loads(cli(["-validate-config", "https://service.invalid/health"]))
    assert report == {"valid": True, "target_count": 1}
    cli(["-timeout", "0", "http://127.0.0.1:1"], expected=2)
    with server() as endpoint:
        output = cli([
            "-proxy-mode", "direct", "-timeout", "2s", "-json",
            endpoint + "/ok", endpoint + "/fail",
        ], expected=1, network="host")
        results = [json.loads(line) for line in output.splitlines()]
        assert [(r["state"], r["status"]) for r in results] == [("UP", 204), ("DOWN", 503)]
        assert results[1]["failure_reasons"] == ["status"]
        metrics = cli(["-proxy-mode", "direct", "-prometheus", endpoint + "/ok"], network="host")
        assert b"uptime_monitor_target_success{" in metrics
    with tempfile.TemporaryDirectory() as temp:
        cert, key = pathlib.Path(temp, "ca.pem"), pathlib.Path(temp, "key.pem")
        run([
            "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
            "-subj", "/CN=uptime-container-test", "-addext", "subjectAltName=IP:127.0.0.1",
            "-keyout", str(key), "-out", str(cert),
        ])
        cert.chmod(0o644)
        context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        context.load_cert_chain(cert, key)
        with server(context) as endpoint:
            rejected = json.loads(cli(["-proxy-mode", "direct", "-json", endpoint + "/ok"], expected=1, network="host"))
            assert rejected["state"] == "DOWN" and rejected["error_kind"] == "tls_verification"
            trusted = json.loads(cli([
                "-proxy-mode", "direct", "-json", "-ca-file", "/test-ca.pem", endpoint + "/ok",
            ], network="host", mounts=[(cert, "/test-ca.pem")]))
            assert trusted["state"] == "UP" and trusted["tls_version"]
    source = "Downloaded container" if args.artifact_directory else "Container build"
    print(f"{source}, non-root/read-only runtime, filesystem, HTTP/TLS, validation and exit-code checks passed.")


if __name__ == "__main__":
    main()
