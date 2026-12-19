"""Exercise the actual CLI's JUnit contract with a separate XML parser.

Uses only Python's standard library and loopback HTTP; no external services.
"""
import argparse
import http.server
import pathlib
import subprocess
import threading
import xml.etree.ElementTree as ET


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True)
    args = parser.parse_args()
    binary = str(pathlib.Path(args.binary).resolve(strict=True))

    class Handler(http.server.BaseHTTPRequestHandler):
        requests = 0

        def do_GET(self):
            Handler.requests += 1
            status = 503 if "bad" in self.path else 204 if "no-content" in self.path else 201 if "created" in self.path else 200
            self.send_response(status)
            if "cookie" in self.path:
                self.send_header("Set-Cookie", "private-cookie=1")
            self.end_headers()
            if status != 204:
                self.wfile.write(b"private-server-response")

        def log_message(self, *_args):
            pass

    server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
    worker = threading.Thread(target=server.serve_forever, daemon=True)
    worker.start()
    url = f"http://127.0.0.1:{server.server_port}/health"

    def invoke(*arguments):
        return subprocess.run(
            [binary, "-junit", "-proxy-mode", "direct", *arguments],
            capture_output=True, timeout=15, check=False,
        )

    try:
        result = invoke("-summary", "-concurrency", "3", url + "?private-a", url + "?bad=private-b", url + "?private-c")
        assert result.returncode == 1, (result.returncode, result.stderr)
        assert Handler.requests == 3
        assert b"private-" not in result.stdout
        assert b"SUMMARY total=3" in result.stderr
        report = ET.fromstring(result.stdout)
        assert report.tag == "testsuites"
        suite = report.find("testsuite")
        assert suite is not None
        assert suite.attrib["tests"] == "3" and suite.attrib["failures"] == "1"
        cases = suite.findall("testcase")
        assert len(cases) == 3
        for index, case in enumerate(cases):
            assert case.attrib["classname"] == "uptime-monitor"
            assert case.attrib["name"] == f"check {index + 1}: {url}"
            assert float(case.attrib["time"]) >= 0
            assert (case.find("failure") is not None) == (index == 1)
        failure = cases[1].find("failure")
        assert "status=503" in failure.text and "failure_reasons=status" in failure.text
        assert float(report.attrib["time"]) == float(suite.attrib["time"])

        result = invoke(url)
        assert result.returncode == 0, result.stderr
        suite = ET.fromstring(result.stdout).find("testsuite")
        assert suite.attrib["tests"] == "1" and suite.attrib["failures"] == "0"
        assert suite.find("testcase/failure") is None
        assert Handler.requests == 4

        result = invoke("-json", url)
        assert result.returncode == 2 and result.stdout == b""
        assert Handler.requests == 4, "invalid output modes sent a request"
        result = invoke("-expect-header-absent", "set-cookie", url + "?cookie=private-marker")
        assert result.returncode == 1 and Handler.requests == 5
        suite = ET.fromstring(result.stdout).find("testsuite")
        assert suite.attrib["failures"] == "1"
        failure = suite.find("testcase/failure")
        assert failure.attrib["type"] == "MISMATCH"
        assert "failure_reasons=response_headers" in failure.text
        assert b"private-" not in result.stdout

        result = invoke("-expect-status", "200,204", url, url + "?no-content", url + "?created")
        assert result.returncode == 1 and Handler.requests == 8
        suite = ET.fromstring(result.stdout).find("testsuite")
        assert suite.attrib["tests"] == "3" and suite.attrib["failures"] == "1"
        cases = suite.findall("testcase")
        assert cases[0].find("failure") is None and cases[1].find("failure") is None
        failure = cases[2].find("failure")
        assert "status=201" in failure.text and "failure_reasons=status" in failure.text
        result = invoke("-expect-status", "200,503", url + "?bad")
        assert result.returncode == 0 and Handler.requests == 9
        assert ET.fromstring(result.stdout).find("testsuite").attrib["failures"] == "0"
        result = invoke("-expect-status", "0,204", url)
        assert result.returncode == 2 and result.stdout == b"" and Handler.requests == 9

        print("JUnit CLI contract passed: independent XML parser, mixed/healthy/invalid exits, privacy and stable duplicate identities")
    finally:
        server.shutdown()
        server.server_close()
        worker.join(timeout=5)


if __name__ == "__main__":
    main()
