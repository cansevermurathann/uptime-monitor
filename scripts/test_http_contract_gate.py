"""Negative controls for the independent executable-output validator."""
import copy
import json
import unittest

import check_http_contract as contract


class OutputGateTests(unittest.TestCase):
    def setUp(self):
        self.cases = contract.cases_for("http://127.0.0.1:12345")
        self.records = []
        for index, case in enumerate(self.cases, 1):
            record = {"check_index": index, "url": case.display, "state": case.state,
                      "status": case.status, "redirect_count": case.redirects,
                      "headers_match": case.headers, "duration_ms": 1.0,
                      "total_duration_ms": 2.0}
            if case.age is not None:
                record["response_age_seconds"] = case.age
            if case.reasons:
                record["failure_reasons"] = case.reasons
            self.records.append(record)

    def output(self, records=None):
        return b"\n".join(json.dumps(item).encode() for item in
                          (self.records if records is None else records)) + b"\n"

    def test_valid_zero_and_omitted_unknown_are_accepted(self):
        contract.validate_json(self.output(), self.cases)

    def test_missing_zero_and_explicit_null_unknown_are_rejected(self):
        for index, replacement in [(0, "remove"), (1, None)]:
            with self.subTest(index=index):
                records = copy.deepcopy(self.records)
                if replacement == "remove":
                    del records[index]["response_age_seconds"]
                else:
                    records[index]["response_age_seconds"] = replacement
                with self.assertRaises(ValueError):
                    contract.validate_json(self.output(records), self.cases)

    def test_wrong_types_counts_and_nonfinite_timings_are_rejected(self):
        for key, value in [("response_age_seconds", False), ("redirect_count", True),
                           ("redirect_count", 3), ("check_index", True),
                           ("duration_ms", float("nan")), ("total_duration_ms", -1)]:
            with self.subTest(key=key, value=value):
                records = copy.deepcopy(self.records)
                records[0][key] = value
                with self.assertRaises(ValueError):
                    contract.validate_json(self.output(records), self.cases)

    def test_reordered_or_missing_duplicate_targets_are_rejected(self):
        records = copy.deepcopy(self.records)
        records[0], records[1] = records[1], records[0]
        for changed in [records, self.records[:-1]]:
            with self.assertRaises(ValueError):
                contract.validate_json(self.output(changed), self.cases)

    def test_wrong_policy_verdict_or_reason_is_rejected(self):
        for key, value in [("state", "UP"), ("headers_match", True),
                           ("failure_reasons", [])]:
            records = copy.deepcopy(self.records)
            records[2][key] = value
            with self.assertRaises(ValueError):
                contract.validate_json(self.output(records), self.cases)

    def test_duplicate_keys_and_mixed_stdout_are_rejected(self):
        data = self.output().replace(b'"check_index": 1', b'"check_index": 1, "check_index": 1', 1)
        with self.assertRaises(ValueError):
            contract.validate_json(data, self.cases)
        with self.assertRaises(ValueError):
            contract.validate_json(b"log message\n" + self.output(), self.cases)

    def test_private_values_and_missing_metric_samples_are_rejected(self):
        records = copy.deepcopy(self.records)
        records[0]["unexpected"] = "private-header"
        with self.assertRaises(ValueError):
            contract.validate_json(self.output(records), self.cases)
        with self.assertRaises(ValueError):
            contract.validate_metrics(b"# no samples\n", self.cases)


if __name__ == "__main__":
    unittest.main()
