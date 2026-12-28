"""Send real Linux signals to an existing CLI; never build or signal other PIDs.

Loopback request arrival is the readiness barrier. Fixed deadlines bound startup,
shutdown and cleanup. The HTTP fixture is released even if a check fails.
"""
import argparse
import http.server
import json
from pathlib import Path
import re
import signal
import subprocess
import sys
import tempfile
import threading
from urllib.parse import urlsplit


SUMMARY = b"SUMMARY total=3 up=1 down=2 slow=0 mismatch=0 expiring=0 canceled=2\n"
PREVIOUS = (b"# previous complete snapshot\n"
            b'uptime_monitor_target_success{target="http://previous.test",check_index="1"} 1\n')


def require(condition, message):
    if not condition:
        raise ValueError(message)


def unique_object(pairs):
    result = {}
    for key, value in pairs:
        require(key not in result, "duplicate JSON key in shutdown output")
        result[key] = value
    return result


def decode_json(data):
    return json.loads(data, object_pairs_hook=unique_object)


def validate_shutdown(code, out, diag, base, partial, snapshot_mode):
    require(code == 130, "shutdown must exit 130, not an OS signal or timeout code")
    require(diag == SUMMARY, "shutdown summary lost completed/canceled counts or mixed diagnostics")
    require(b"private-" not in out + diag, "private fixture value leaked")
    if snapshot_mode:
        require(out == b"", "snapshot shutdown wrote stdout")
        return
    lines = out.splitlines()
    require(len(lines) == 3, "shutdown must emit exactly one record per target")
    for index, (line, path) in enumerate(zip(lines, ("/fast", "/slow", "/queued")), 1):
        record = decode_json(line)
        require(isinstance(record, dict) and record.get("url") == base + path,
                "shutdown result target/order changed")
        require(type(record.get("check_index")) is int and record["check_index"] == index,
                "shutdown result index changed")
        if index == 1:
            require(record.get("state") == "UP" and record.get("status") == 200
                    and record.get("json_matches") is True and not record.get("failure_reasons")
                    and "error_kind" not in record, "completed result was lost during shutdown")
        else:
            statuses = (0, 200) if index == 2 and partial else (0,)
            require(record.get("state") == "DOWN" and type(record.get("status")) is int
                    and record.get("status") in statuses
                    and record.get("error_kind") == "canceled"
                    and record.get("failure_reasons") == ["request"],
                    "in-flight/queued result was not classified as canceled")
            require("json_matches" not in record and "json_body_too_large" not in record,
                    "canceled read invented a completed JSON observation")


def validate_side_effects(calls, snapshot, directory):
    require(calls == ["/fast", "/slow"], "queued request or application retry reached the service")
    require(snapshot.read_bytes() == PREVIOUS, "shutdown replaced the previous good snapshot")
    require(sorted(p.name for p in directory.iterdir()) == [snapshot.name],
            "shutdown left a staging file")


def check_case(binary, shutdown_signal, partial, snapshot_mode):
    ready = threading.Event()
    release = threading.Event()
    calls = []
    lock = threading.Lock()

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            path = urlsplit(self.path).path
            with lock:
                calls.append(path)
            if path == "/slow":
                if partial:
                    self.send_response(200)
                    self.send_header("Content-Length", "100")
                    self.end_headers()
                    self.wfile.write(b'{"ready":')
                    self.wfile.flush()
                ready.set()
                release.wait(15)
                return
            data = b'{"ready":true,"detail":"private-response"}'
            self.send_response(200)
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def log_message(self, *_args):
            pass

    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    server.daemon_threads = True
    worker = threading.Thread(target=lambda: server.serve_forever(poll_interval=0.01), daemon=True)
    worker.start()
    base = "http://127.0.0.1:" + str(server.server_port)
    process = None
    try:
        with tempfile.TemporaryDirectory(prefix="uptime shutdown ") as temp:
            directory = Path(temp)
            snapshot = directory / "checks.prom"
            snapshot.write_bytes(PREVIOUS)
            args = [binary, "-proxy-mode", "direct", "-summary", "-concurrency", "1",
                    "-timeout", "30s", "-deadline", "1m", "-expect-json",
                    '{"pointer":"/ready","value":true}']
            args += ["-prometheus-file", str(snapshot)] if snapshot_mode else ["-json"]
            args += [base + path + "?private-query" for path in ("/fast", "/slow", "/queued")]
            try:
                process = subprocess.Popen(args, stdin=subprocess.DEVNULL,
                                           stdout=subprocess.PIPE, stderr=subprocess.PIPE)
                require(ready.wait(6), "CLI did not reach the slow target before readiness deadline")
                # One worker has completed /fast and is blocked on /slow.
                # Signal only this child after signal handlers are installed.
                process.send_signal(shutdown_signal)
                out, diag = process.communicate(timeout=6)
                validate_shutdown(process.returncode, out, diag, base, partial, snapshot_mode)
                with lock:
                    observed = list(calls)
                validate_side_effects(observed, snapshot, directory)
            finally:
                # Reap even a broken child, before deleting its temporary directory.
                if process is not None:
                    if process.poll() is None:
                        process.kill()
                    process.communicate(timeout=3)
    finally:
        release.set()
        server.shutdown()
        server.server_close()
        worker.join(timeout=3)
        require(not worker.is_alive(), "fixture server failed to stop")


def check_binary(binary, expected_revision=None):
    require(sys.platform.startswith("linux"), "native shutdown contract requires Linux")
    binary = str(Path(binary).resolve(strict=True))
    require(Path(binary).is_file(), "binary is not a file")
    if expected_revision is not None:
        require(re.fullmatch(r"[0-9a-f]{40}", expected_revision), "invalid expected revision")
        version = subprocess.run([binary, "-version"], stdin=subprocess.DEVNULL,
                                 capture_output=True, timeout=6, check=False)
        require(version.returncode == 0, "version command failed")
        info = decode_json(version.stdout)
        require(info.get("name") == "uptime-monitor" and info.get("revision") == expected_revision
                and info.get("modified") is False, "binary differs from the expected clean revision")
    for shutdown_signal in (signal.SIGINT, signal.SIGTERM):
        for partial in (False, True):
            for snapshot_mode in (False, True):
                check_case(binary, shutdown_signal, partial, snapshot_mode)
    print("Shutdown contract passed: 8 native signal cases; completed/queued results, privacy and snapshot cleanup")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True)
    parser.add_argument("--expected-revision")
    args = parser.parse_args()
    check_binary(args.binary, args.expected_revision)


if __name__ == "__main__":
    main()
