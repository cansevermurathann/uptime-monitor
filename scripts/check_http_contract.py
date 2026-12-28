"""Check an existing Uptime Monitor executable using only loopback HTTP.

No Go build, external service or third-party Python dependency is used.
"""
import argparse
import gzip
from collections import Counter
from dataclasses import dataclass
import http.server
import json
import math
from pathlib import Path
import re
import shlex
import subprocess
import tempfile
import threading
from urllib.parse import parse_qs, urlsplit
import xml.etree.ElementTree as ET


def require(condition, message):
    if not condition:
        raise ValueError(message)


@dataclass(frozen=True)
class Case:
    target: str
    display: str
    state: str
    status: int
    age: int | None
    redirects: int
    headers: bool

    @property
    def reasons(self):
        return ["response_headers"] if not self.headers else ["status"] if self.status == 503 else []


def cases_for(base):
    def health(name, state="UP", status=204, age=None, headers=True):
        return Case(base + "/health?case=" + name + "&private-query", base + "/health",
                    state, status, age, 0, headers)
    return [
        health("zero", age=0),
        health("unknown"),
        health("bad-policy", state="MISMATCH", age=120, headers=False),
        health("duplicate"),
        Case(base + "/start?private-original", base + "/start", "UP", 204, 42, 2, True),
        health("down", state="DOWN", status=503, age=7),
        health("missing"),
    ]


def private_free(data):
    require(b"private-" not in data, "private fixture marker leaked into output")


def unique_object(pairs):
    result = {}
    for key, value in pairs:
        require(key not in result, "duplicate JSON key")
        result[key] = value
    return result


def decode_json(data):
    return json.loads(data, object_pairs_hook=unique_object)


def validate_json(data, cases):
    private_free(data)
    lines = data.splitlines()
    require(len(lines) == len(cases), "JSON record count differs from target count")
    for index, (line, case) in enumerate(zip(lines, cases), 1):
        result = decode_json(line)
        require(isinstance(result, dict), "JSON result is not an object")
        for key, wanted in [("check_index", index), ("status", case.status),
                            ("redirect_count", case.redirects)]:
            require(type(result.get(key)) is int and result[key] == wanted, "wrong integer field: " + key)
        require(result.get("url") == case.display and result.get("state") == case.state,
                "wrong result identity or state")
        require(type(result.get("headers_match")) is bool and result["headers_match"] == case.headers,
                "wrong header verdict")
        if case.age is None:
            require("response_age_seconds" not in result, "unknown age was serialized")
        else:
            require(type(result.get("response_age_seconds")) is int
                    and result["response_age_seconds"] == case.age, "known age was lost or changed")
        require(result.get("failure_reasons", []) == case.reasons, "wrong failure reasons")
        for key in ["duration_ms", "total_duration_ms"]:
            value = result.get(key)
            require(type(value) in (int, float) and math.isfinite(value) and value >= 0,
                    "invalid duration field")


def validate_text(data, cases):
    private_free(data)
    lines = data.decode("utf-8").splitlines()
    require(len(lines) == len(cases), "text result count differs from target count")
    for index, (line, case) in enumerate(zip(lines, cases), 1):
        tokens = shlex.split(line)
        require(tokens[0] == case.state, "wrong text state")
        fields = {}
        for token in tokens[1:]:
            key, separator, value = token.partition("=")
            require(separator and key not in fields, "invalid or repeated text field")
            fields[key] = value
        for key, wanted in [("status", str(case.status)), ("check_index", str(index)),
                            ("redirect_count", str(case.redirects)), ("url", case.display)]:
            require(fields.get(key) == wanted, "wrong text field: " + key)
        require(fields.get("failure_reasons", "") == ",".join(case.reasons), "wrong text reasons")
        if case.age is None:
            require("response_age" not in fields, "text invented age")
        else:
            require(fields.get("response_age") == str(case.age) + "s", "wrong text age")


def validate_metrics(data, cases):
    private_free(data)
    lines = data.decode("utf-8").splitlines()
    for name, wanted in [
        ("uptime_monitor_response_age_seconds", [
            (i, c, c.age) for i, c in enumerate(cases, 1) if c.age is not None]),
        ("uptime_monitor_redirects_followed", [
            (i, c, c.redirects) for i, c in enumerate(cases, 1)]),
        ("uptime_monitor_http_status_code", [
            (i, c, c.status) for i, c in enumerate(cases, 1)]),
    ]:
        actual = [line for line in lines if line.startswith(name + "{")]
        expected = [name + '{target="' + c.display + '",check_index="' + str(i) + '"} ' + str(value)
                    for i, c, value in wanted]
        require(actual == expected, "wrong indexed metric family: " + name)
    # This is a focused sample check. CI's separate promtool job validates the
    # complete exposition grammar; do not claim to replace its parser/linter.
    for i, case in enumerate(cases, 1):
        sample = ('uptime_monitor_target_state{target="' + case.display + '",check_index="'
                  + str(i) + '",state="' + case.state + '"} 1')
        require(sample in lines, "wrong metric state")


def validate_junit(data, cases):
    private_free(data)
    report = ET.fromstring(data)
    require(report.tag == "testsuites", "wrong JUnit root")
    suite = report.find("testsuite")
    require(suite is not None and suite.get("tests") == str(len(cases))
            and suite.get("failures") == str(sum(case.state != "UP" for case in cases)), "wrong JUnit totals")
    entries = suite.findall("testcase")
    require(len(entries) == len(cases), "wrong JUnit case count")
    for i, (entry, case) in enumerate(zip(entries, cases), 1):
        require(entry.get("name") == "check " + str(i) + ": " + case.display,
                "wrong JUnit identity")
        failure = entry.find("failure")
        require((failure is not None) == (case.state != "UP"), "wrong JUnit verdict")
        if failure is not None:
            require(failure.get("type") == case.state and
                    "failure_reasons=" + ",".join(case.reasons) in (failure.text or ""),
                    "wrong JUnit failure detail")



def validate_target_diagnostic(result, index, reason):
    require(result.returncode == 2 and result.stdout == b"",
            "invalid target must exit 2 without stdout")
    require(result.stderr == ("target " + str(index) + ": " + reason + "\n").encode("utf-8"),
            "wrong indexed target diagnostic")
    private_free(result.stderr)


def check_binary(binary, expected_revision=None):
    binary = str(Path(binary).resolve(strict=True))
    require(Path(binary).is_file(), "binary is not a file")

    def invoke(arguments):
        return subprocess.run([binary, *arguments], capture_output=True, timeout=20, check=False)

    if expected_revision is not None:
        require(re.fullmatch(r"[0-9a-f]{40}", expected_revision), "invalid expected revision")
        version = invoke(["-version"])
        require(version.returncode == 0, "binary version command failed")
        info = decode_json(version.stdout)
        require(info.get("name") == "uptime-monitor" and info.get("revision") == expected_revision
                and info.get("modified") is False, "binary provenance differs from expected clean commit")

    calls = []
    lock = threading.Lock()

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_HEAD(self):
            self.do_GET()

        def do_GET(self):
            with lock:
                calls.append(self.command)
            path = urlsplit(self.path)
            case = parse_qs(path.query).get("case", [""])[0]
            if path.path in ("/start", "/middle"):
                self.send_response(302 if path.path == "/start" else 307)
                self.send_header("Location", "/middle?private-redirect" if path.path == "/start" else "/final")
                self.send_header("Age", "999")
                self.end_headers()
                return
            self.send_response(503 if case == "down" else 204)
            self.send_header("Cache-Control", 'extension="no-store"' if case == "bad-policy" else "No-StOrE, private")
            if path.path == "/final":
                self.send_header("Age", "42")
            elif case == "zero":
                self.send_header("Age", "0")
            elif case == "unknown":
                self.send_header("Age", "private-age-marker")
            elif case == "duplicate":
                self.send_header("Age", "12")
                self.send_header("Age", "12")
            elif case == "bad-policy":
                self.send_header("Age", "120")
            elif case == "down":
                self.send_header("Age", "7")
            self.end_headers()

        def log_message(self, *_args):
            pass

    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    server.daemon_threads = True
    worker = threading.Thread(target=server.serve_forever, daemon=True)
    worker.start()
    cases = cases_for("http://127.0.0.1:" + str(server.server_port))
    targets = [case.target for case in cases]
    common = ["-proxy-mode", "direct", "-timeout", "2s", "-deadline", "5s",
              "-concurrency", "3", "-max-redirects", "2", "-expect-no-store", "-http-mode", "http1"]
    try:
        with tempfile.TemporaryDirectory(prefix="uptime contract ") as temp:
            for method in ("GET", "HEAD"):
                for mode in ("json", "text", "prometheus", "snapshot", "junit"):
                    path = Path(temp) / (method + ".prom")
                    flags = ["-prometheus-file", str(path)] if mode == "snapshot" else ([] if mode == "text" else ["-" + mode])
                    before = len(calls)
                    result = invoke([*common, "-method", method, *flags, *targets])
                    require(result.returncode == 1, "mixed unhealthy batch must exit 1")
                    private_free(result.stderr)
                    require(calls[before:] == [method] * 9, "wrong request count or redirected method")
                    data = result.stdout
                    if mode == "snapshot":
                        require(data == b"", "snapshot mixed output onto stdout")
                        data = path.read_bytes()
                    validators = {"json": validate_json, "text": validate_text,
                                  "prometheus": validate_metrics, "snapshot": validate_metrics,
                                  "junit": validate_junit}
                    validators[mode](data, cases)
                    print("HTTP executable contract passed:", method, mode)

            before = len(calls)
            snapshot = Path(temp) / "preserved.prom"
            snapshot.write_bytes(b"previous snapshot")
            result = invoke([*common, "-validate-config", "-prometheus-file", str(snapshot), *targets])
            require(result.returncode == 0 and decode_json(result.stdout) == {
                "valid": True, "target_count": len(cases)}, "configuration report changed")
            require(snapshot.read_bytes() == b"previous snapshot", "validation changed a snapshot")
            result = invoke([*common, "-json", "-expect-header-absent", "Cache-Control", *targets])
            require(result.returncode == 2 and result.stdout == b"", "contradictory policy was accepted")
            result = invoke([*common, "-expect-http-version", "2.0",
                             "-prometheus-file", str(snapshot), *targets])
            require(result.returncode == 2 and result.stdout == b"" and
                    result.stderr == b"http-mode http1 cannot be combined with expect-http-version 2.0\n",
                    "contradictory HTTP mode was accepted or exposed configuration")
            require(snapshot.read_bytes() == b"previous snapshot", "invalid HTTP mode changed a snapshot")
            first = '{"pointer":"/private-field","value":"private-first"}'
            second = '{"pointer":"/private-field","value":"private-second"}'
            for validate in (False, True):
                extra = ["-validate-config"] if validate else []
                result = invoke([*common, *extra, "-expect-json", first, "-expect-json", second,
                                 "-prometheus-file", str(snapshot), *targets])
                require(result.returncode == 2 and result.stdout == b"" and
                        result.stderr == b"expect-json has conflicting values for the same JSON Pointer\n",
                        "conflicting JSON values were not rejected privately before requests")
                require(snapshot.read_bytes() == b"previous snapshot", "JSON conflict changed a snapshot")
            result = invoke([*common, "-validate-config", "-expect-json", first, "-expect-json", first,
                             "-expect-json-exists", "/private-field", *targets])
            require(result.returncode == 0 and decode_json(result.stdout) == {
                "valid": True, "target_count": len(cases)}, "equivalent JSON assertions were rejected")
            private_free(result.stdout + result.stderr)
            require(len(calls) == before, "configuration validation contacted a service")
            private_free(result.stderr)

            # Audit the real executable's safe diagnostics before any service
            # request, including a merged BOM/CRLF inventory plus arguments.
            inventory = Path(temp) / "diagnostic targets.txt"
            inventory.write_bytes(("\ufeff# list\r\n" + targets[0] + "\r\n\r\n" +
                                   targets[0] + "\r\n").encode("utf-8"))
            invalid = "http://private-host.test:0/private-path?private-query#private-fragment"
            reason = "each target must have a valid host and a port from 1 to 65535; IPv6 literals require brackets"
            for validate in (False, True):
                extra = ["-validate-config"] if validate else []
                result = invoke([*common, *extra, "-file", str(inventory),
                                 "-prometheus-file", str(snapshot), invalid])
                validate_target_diagnostic(result, 3, reason)
                require(snapshot.read_bytes() == b"previous snapshot", "invalid target changed a snapshot")
            require(len(calls) == before, "invalid targets contacted a service")
            print("Indexed target diagnostic contract passed: merged input, privacy, exit 2 and no side effects")
        print("HTTP executable contract passed: zero/unknown age, redirects, no-store, privacy and exits")
    finally:
        server.shutdown()
        server.server_close()
        worker.join(timeout=5)



def encoded_request_targets():
    # Literal wire targets: do not parse/unquote these expected values.
    query = "?token=private-query%26value+plus&literal=%2525&empty=&dup=one&dup=two"
    return [path + query for path in [
        "/objects/team%2Fservice", "/objects/team%2fservice",
        "/objects/literal%252Fvalue", "/objects/a%26b%3Dc",
        "/objects/percent%25+plus", "/objects/%E2%9C%93",
    ]] + ["/objects/team%2Fservice?token=private-second%2Bquery"]


def encoded_cases_for(base):
    return [Case(base + target + "#private-fragment", base + target.partition("?")[0],
                 "UP", 204, None, 0, True) for target in encoded_request_targets()]


def validate_request_targets(calls, method, targets):
    # Concurrency may reorder requests; multiplicity and method must still match.
    require(Counter(calls) == Counter((method, target) for target in targets),
            "wire request method, target bytes or multiplicity changed")


def check_encoded_targets(binary):
    calls = []
    lock = threading.Lock()
    expected = encoded_request_targets()

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_HEAD(self):
            self.do_GET()

        def do_GET(self):
            with lock:
                calls.append((self.command, self.path))
            # A decoded/normalized target gets a different HTTP verdict as well
            # as failing the independent raw-request audit below.
            self.send_response(204 if self.path in expected else 418)
            self.send_header("Cache-Control", "no-store")
            self.end_headers()

        def log_message(self, *_args):
            pass

    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    server.daemon_threads = True
    worker = threading.Thread(target=server.serve_forever, daemon=True)
    worker.start()
    cases = encoded_cases_for("http://127.0.0.1:" + str(server.server_port))
    targets = [case.target for case in cases]
    # Exercise inventory parsing too, including Windows line endings and BOM.
    inventory = ("\ufeff# encoded targets\r\n\r\n" + "\r\n".join(targets) + "\r\n").encode("utf-8")
    common = ["-proxy-mode", "direct", "-timeout", "2s", "-deadline", "5s",
              "-concurrency", "3", "-expect-no-store"]
    validators = {"json": validate_json, "text": validate_text,
                  "prometheus": validate_metrics, "snapshot": validate_metrics,
                  "junit": validate_junit}
    try:
        with tempfile.TemporaryDirectory(prefix="uptime encoded URLs ") as temp:
            inventory_path = Path(temp) / "targets with spaces.txt"
            inventory_path.write_bytes(inventory)
            for method in ("GET", "HEAD"):
                for source in ("arguments", "file", "stdin"):
                    source_flags = (targets if source == "arguments" else
                                    ["-file", "-" if source == "stdin" else str(inventory_path)])
                    for mode, validate in validators.items():
                        snapshot = Path(temp) / "encoded.prom"
                        flags = (["-prometheus-file", str(snapshot)] if mode == "snapshot" else
                                 [] if mode == "text" else ["-" + mode])
                        with lock:
                            calls.clear()
                        result = subprocess.run(
                            [binary, *common, "-method", method, *flags, *source_flags],
                            input=inventory if source == "stdin" else None,
                            capture_output=True, timeout=20, check=False)
                        require(result.returncode == 0, "encoded-target batch must exit 0")
                        private_free(result.stderr)
                        with lock:
                            observed = list(calls)
                        validate_request_targets(observed, method, expected)
                        data = result.stdout
                        if mode == "snapshot":
                            require(data == b"", "snapshot mixed output onto stdout")
                            data = snapshot.read_bytes()
                        validate(data, cases)
            print("Encoded URL contract passed: raw routing, GET/HEAD, arguments/file/stdin, all five outputs")
    finally:
        server.shutdown()
        server.server_close()
        worker.join(timeout=5)



def validate_json_limit_records(data, display):
    private_free(data)
    lines = data.splitlines()
    require(len(lines) == 2, "wrong JSON limit result count")
    for index, (line, large) in enumerate(zip(lines, (False, True)), 1):
        result = decode_json(line)
        require(type(result.get("check_index")) is int and result["check_index"] == index
                and result.get("url") == display, "wrong JSON limit result identity")
        require(type(result.get("json_body_too_large")) is bool
                and result["json_body_too_large"] == large, "wrong or missing body-limit observation")
        require(type(result.get("json_matches")) is bool and result["json_matches"] == (not large)
                and result.get("state") == ("MISMATCH" if large else "UP"),
                "body-limit observation changed assertion behavior")
        require(result.get("failure_reasons", []) == (["json"] if large else []),
                "wrong body-limit failure reason")


def check_json_limit(binary):
    document = b'{"status":"healthy","detail":"private-body-marker"}'
    exact = document + b" " * (65536 - len(document))
    oversized = gzip.compress(exact + b" ")
    calls = []
    lock = threading.Lock()

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            with lock:
                calls.append(self.path)
            large = self.path == "/body?case=over"
            data = oversized if large else exact
            self.send_response(200)
            if large:
                self.send_header("Content-Encoding", "gzip")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def log_message(self, *_args):
            pass

    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    server.daemon_threads = True
    worker = threading.Thread(target=server.serve_forever, daemon=True)
    worker.start()
    base = "http://127.0.0.1:" + str(server.server_port)
    display = base + "/body"
    common = ["-proxy-mode", "direct", "-timeout", "2s", "-deadline", "5s",
              "-concurrency", "2", "-expect-json", '{"pointer":"/status","value":"healthy"}',
              "-expect-json-exists", "/detail", "-expect-json-type",
              '{"pointer":"/status","type":"string"}']
    targets = [display + "?case=exact", display + "?case=over"]
    try:
        with tempfile.TemporaryDirectory(prefix="uptime JSON limit ") as temp:
            for mode in ("json", "text", "prometheus", "snapshot", "junit"):
                snapshot = Path(temp) / "limit.prom"
                flags = (["-prometheus-file", str(snapshot)] if mode == "snapshot" else
                         [] if mode == "text" else ["-" + mode])
                result = subprocess.run([binary, *common, *flags, *targets],
                                        capture_output=True, timeout=20, check=False)
                require(result.returncode == 1, "mixed JSON-size batch must exit 1")
                private_free(result.stderr)
                data = result.stdout
                if mode == "snapshot":
                    require(data == b"", "snapshot mixed stdout")
                    data = snapshot.read_bytes()
                private_free(data)
                if mode == "json":
                    validate_json_limit_records(data, display)
                elif mode == "text":
                    lines = data.decode().splitlines()
                    require(len(lines) == 2 and lines[0].startswith("UP ")
                            and lines[1].startswith("MISMATCH "), "wrong body-limit text verdicts")
                    for line, large in zip(lines, ("false", "true")):
                        require("json_body_too_large=" + large in shlex.split(line),
                                "missing body-limit text observation")
                elif mode == "junit":
                    suite = ET.fromstring(data).find("testsuite")
                    require(suite is not None and suite.get("tests") == "2"
                            and suite.get("failures") == "1", "wrong JSON limit JUnit totals")
                    entries = suite.findall("testcase")
                    require(len(entries) == 2 and entries[0].find("failure") is None,
                            "wrong JSON limit JUnit passing case")
                    failure = entries[1].find("failure")
                    require(failure is not None and failure.get("type") == "MISMATCH"
                            and "json_body_too_large=true" in (failure.text or ""),
                            "missing body-limit JUnit detail")
                else:
                    samples = [line for line in data.decode().splitlines()
                               if line.startswith("uptime_monitor_json_body_too_large{")]
                    require(samples == [
                        'uptime_monitor_json_body_too_large{target="' + display + '",check_index="1"} 0',
                        'uptime_monitor_json_body_too_large{target="' + display + '",check_index="2"} 1'],
                        "wrong body-limit metric samples")
            # The absent selector must fail even though the fixed value and
            # another presence selector pass in the exact-size document.
            result = subprocess.run(
                [binary, *common, "-json", "-expect-json-exists", "/absent", targets[0]],
                capture_output=True, timeout=20, check=False)
            require(result.returncode == 1, "missing JSON member must fail")
            private_free(result.stdout + result.stderr)
            record = decode_json(result.stdout)
            require(record.get("state") == "MISMATCH" and record.get("json_matches") is False
                    and record.get("json_body_too_large") is False
                    and record.get("failure_reasons") == ["json"],
                    "presence assertion was ignored or changed existing diagnostics")
            with lock:
                validate_request_targets([("GET", target) for target in calls], "GET",
                                         ["/body?case=exact", "/body?case=over"] * 5 + ["/body?case=exact"])
            print("JSON body-limit/presence contract passed: exact 64 KiB, gzip overflow, AND selectors, all five outputs")
    finally:
        server.shutdown()
        server.server_close()
        worker.join(timeout=5)


def check_json_types(binary):
    """Exercise type-only verdicts in all outputs, then AND/preflight behavior."""
    calls = []
    lock = threading.Lock()

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            path = urlsplit(self.path).path
            with lock:
                calls.append(path)
            document = {"ready": True, "uptime": 0, "detail": "private-body"}
            if path == "/missing":
                del document["uptime"]
            elif path in ("/wrong", "/down"):
                document["uptime"] = "private-wrong-type"
            data = json.dumps(document).encode()
            self.send_response(503 if path == "/down" else 200)
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def log_message(self, *_args):
            pass

    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    server.daemon_threads = True
    worker = threading.Thread(target=server.serve_forever, daemon=True)
    worker.start()
    base = "http://127.0.0.1:" + str(server.server_port)
    paths = ["/pass", "/wrong", "/missing", "/down"]
    states = ["UP", "MISMATCH", "MISMATCH", "DOWN"]
    common = ["-proxy-mode", "direct", "-timeout", "2s", "-deadline", "5s",
              "-expect-json-type", '{"pointer":"/uptime","type":"number"}']
    try:
        with tempfile.TemporaryDirectory(prefix="uptime JSON type ") as temp:
            snapshot = Path(temp) / "types.prom"
            for mode in ("json", "text", "prometheus", "snapshot", "junit"):
                flags = (["-prometheus-file", str(snapshot)] if mode == "snapshot" else
                         [] if mode == "text" else ["-" + mode])
                result = subprocess.run(
                    [binary, *common, *flags, *[base + p + "?private-query" for p in paths]],
                    capture_output=True, timeout=20, check=False)
                require(result.returncode == 1 and result.stderr == b"", "wrong JSON type exit/diagnostic")
                data = result.stdout
                if mode == "snapshot":
                    require(data == b"", "type snapshot mixed stdout")
                    data = snapshot.read_bytes()
                private_free(data)
                if mode == "json":
                    records = [decode_json(line) for line in data.splitlines()]
                    require(len(records) == 4, "wrong type record count")
                    for index, (record, state) in enumerate(zip(records, states), 1):
                        require(record.get("state") == state and record.get("check_index") == index
                                and record.get("json_matches") is (state == "UP")
                                and record.get("json_body_too_large") is False,
                                "wrong type JSON observation")
                        require(record.get("failure_reasons", []) ==
                                ([] if state == "UP" else ["status", "json"] if state == "DOWN" else ["json"]),
                                "wrong type failure precedence")
                elif mode == "text":
                    lines = data.decode().splitlines()
                    require(len(lines) == 4 and all(line.startswith(state + " ")
                            for line, state in zip(lines, states)), "wrong type text verdicts")
                elif mode == "junit":
                    suite = ET.fromstring(data).find("testsuite")
                    require(suite is not None and suite.get("tests") == "4"
                            and suite.get("failures") == "3", "wrong type JUnit totals")
                    entries = suite.findall("testcase")
                    require(len(entries) == 4 and entries[0].find("failure") is None,
                            "wrong type JUnit passing case")
                    require([entry.find("failure").get("type") for entry in entries[1:]] == states[1:],
                            "wrong type JUnit failures")
                else:
                    samples = [line for line in data.decode().splitlines()
                               if line.startswith("uptime_monitor_target_state{")]
                    require(samples == [
                        'uptime_monitor_target_state{target="' + base + path + '",check_index="'
                        + str(index) + '",state="' + state + '"} 1'
                        for index, (path, state) in enumerate(zip(paths, states), 1)],
                        "wrong type metric verdicts")
            # A passing type assertion cannot hide another failed assertion.
            result = subprocess.run(
                [binary, *common, "-json", "-expect-json-exists", "/ready", "-expect-json",
                 '{"pointer":"/ready","value":false}', base + "/pass"],
                capture_output=True, timeout=20, check=False)
            require(result.returncode == 1 and decode_json(result.stdout).get("json_matches") is False,
                    "type assertion bypassed AND evaluation")
            private_free(result.stdout + result.stderr)
            result = subprocess.run(
                [binary, "-proxy-mode", "direct", "-json", "-expect-json-type",
                 '{"pointer":"/absent","type":"null"}', base + "/pass"],
                capture_output=True, timeout=20, check=False)
            require(result.returncode == 1 and decode_json(result.stdout).get("json_matches") is False,
                    "missing member passed null type assertion")
            private_free(result.stdout + result.stderr)
            for extra in (
                ["-expect-json-type", '{"pointer":"/private-field","type":"integer"}'],
                ["-expect-json-type", '{"pointer":"/uptime","type":"string"}'],
                ["-expect-json", '{"pointer":"/uptime","value":"private-value"}'],
                ["-method", "HEAD"],
            ):
                for validate in ([], ["-validate-config"]):
                    snapshot.write_bytes(b"previous\n")
                    result = subprocess.run(
                        [binary, *common, *extra, *validate, "-prometheus-file", str(snapshot), base + "/pass"],
                        capture_output=True, timeout=20, check=False)
                    require(result.returncode == 2 and result.stdout == b"" and result.stderr,
                            "invalid type config was not rejected before output")
                    private_free(result.stderr)
                    require(snapshot.read_bytes() == b"previous\n" and list(Path(temp).iterdir()) == [snapshot],
                            "invalid type config changed snapshot or staged output")
            with lock:
                require(Counter(calls) == Counter(paths * 5 + ["/pass", "/pass"]),
                        "type assertions sent extra requests or preflight contacted a service")
        print("JSON type contract passed: type-only checks, all five outputs, AND, null/missing, private preflight")
    finally:
        server.shutdown()
        server.server_close()
        worker.join(timeout=5)




def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True)
    parser.add_argument("--expected-revision")
    args = parser.parse_args()
    check_binary(args.binary, args.expected_revision)
    check_encoded_targets(str(Path(args.binary).resolve(strict=True)))
    check_json_limit(str(Path(args.binary).resolve(strict=True)))
    check_json_types(str(Path(args.binary).resolve(strict=True)))


if __name__ == "__main__":
    main()
