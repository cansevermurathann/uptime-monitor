"""Negative controls for the native-signal executable acceptance gate."""
import copy
import json
from pathlib import Path
import tempfile
import unittest

import check_shutdown_contract as contract


class ShutdownGateTests(unittest.TestCase):
    base = "http://127.0.0.1:12345"

    def records(self):
        return [
            {"url": self.base + "/fast", "check_index": 1, "state": "UP", "status": 200,
             "json_matches": True},
            {"url": self.base + "/slow", "check_index": 2, "state": "DOWN", "status": 0,
             "error_kind": "canceled", "failure_reasons": ["request"]},
            {"url": self.base + "/queued", "check_index": 3, "state": "DOWN", "status": 0,
             "error_kind": "canceled", "failure_reasons": ["request"]},
        ]

    def output(self, records=None):
        return b"\n".join(json.dumps(record).encode() for record in
                          (self.records() if records is None else records)) + b"\n"

    def validate(self, out=None, code=130, diag=contract.SUMMARY, partial=False, snapshot=False):
        contract.validate_shutdown(code, self.output() if out is None else out, diag,
                                   self.base, partial, snapshot)

    def test_valid_completed_and_canceled_records(self):
        self.validate()
        records = self.records()
        records[1]["status"] = 200
        self.validate(self.output(records), partial=True)
        self.validate(b"", snapshot=True)

    def test_signal_termination_timeout_or_false_success_is_rejected(self):
        for code in (-2, -15, 0, 1, 2, 124):
            with self.subTest(code=code), self.assertRaises(ValueError):
                self.validate(code=code)

    def test_wrong_summary_extra_diagnostics_or_snapshot_stdout_is_rejected(self):
        for diag in (b"", contract.SUMMARY.replace(b"canceled=2", b"canceled=1"),
                     contract.SUMMARY + b"private-detail\n"):
            with self.subTest(diag=diag), self.assertRaises(ValueError):
                self.validate(diag=diag)
        with self.assertRaises(ValueError):
            self.validate(b"unexpected", snapshot=True)

    def test_lost_completed_observation_or_wrong_cancel_classification_is_rejected(self):
        for index, key, value in (
            (0, "state", "DOWN"), (0, "json_matches", False), (0, "status", 0),
            (1, "error_kind", "timeout"), (1, "failure_reasons", ["status"]),
            (1, "json_matches", False), (1, "json_body_too_large", False),
            (2, "status", 200), (2, "check_index", True), (1, "status", False),
        ):
            with self.subTest(change=(index, key, value)), self.assertRaises(ValueError):
                records = self.records()
                records[index][key] = value
                self.validate(self.output(records))

    def test_flushed_headers_are_optional_only_for_partial_slow_response(self):
        records = self.records()
        records[1]["status"] = 200
        with self.assertRaises(ValueError):
            self.validate(self.output(records))

    def test_wrong_count_order_mixed_output_and_duplicate_keys_are_rejected(self):
        records = self.records()
        reordered = copy.deepcopy(records)
        reordered[1], reordered[2] = reordered[2], reordered[1]
        for out in (self.output(records[:-1]), self.output(records + [records[0]]),
                    self.output(reordered), b"log\n" + self.output(),
                    self.output().replace(b'"status": 0', b'"status": 0, "status": 0', 1)):
            with self.subTest(out=out), self.assertRaises(ValueError):
                self.validate(out)

    def test_query_or_response_marker_leak_is_rejected(self):
        records = self.records()
        records[1]["error"] = "private-response"
        with self.assertRaises(ValueError):
            self.validate(self.output(records))
        records = self.records()
        records[0]["url"] += "?token=anything"
        with self.assertRaises(ValueError):
            self.validate(self.output(records))

    def test_queue_retry_snapshot_replacement_and_staging_are_rejected(self):
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            snapshot = directory / "checks.prom"
            snapshot.write_bytes(contract.PREVIOUS)
            contract.validate_side_effects(["/fast", "/slow"], snapshot, directory)
            for calls in (["/fast", "/slow", "/queued"], ["/fast", "/slow", "/slow"]):
                with self.subTest(calls=calls), self.assertRaises(ValueError):
                    contract.validate_side_effects(calls, snapshot, directory)
            snapshot.write_bytes(b"new canceled snapshot")
            with self.assertRaises(ValueError):
                contract.validate_side_effects(["/fast", "/slow"], snapshot, directory)
            snapshot.write_bytes(contract.PREVIOUS)
            (directory / ".uptime-monitor-leftover").touch()
            with self.assertRaises(ValueError):
                contract.validate_side_effects(["/fast", "/slow"], snapshot, directory)


if __name__ == "__main__":
    unittest.main()
