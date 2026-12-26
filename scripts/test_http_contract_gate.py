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



class EncodedTargetGateTests(unittest.TestCase):
    def setUp(self):
        self.targets = contract.encoded_request_targets()
        self.calls = [("GET", target) for target in self.targets]

    def test_concurrent_order_is_allowed_and_multiplicity_preserved(self):
        contract.validate_request_targets(list(reversed(self.calls)), "GET", self.targets)
        contract.validate_request_targets([*self.calls, self.calls[0]], "GET",
                                          [*self.targets, self.targets[0]])

    def test_decoding_escaping_case_and_query_changes_are_rejected(self):
        for old, new in [("%2F", "/"), ("%252F", "%2F"), ("%26", "&"),
                         ("%25", "%"), ("+", " "), ("%2F", "%2f"),
                         ("dup=one&dup=two", "dup=two&dup=one")]:
            with self.subTest(change=(old, new)):
                changed = [("GET", target.replace(old, new)) for target in self.targets]
                with self.assertRaises(ValueError):
                    contract.validate_request_targets(changed, "GET", self.targets)

    def test_missing_extra_fragment_and_wrong_method_are_rejected(self):
        for calls in [self.calls[:-1], self.calls + [self.calls[0]],
                      [("HEAD", target) for target in self.targets],
                      [("GET", target + "#private-fragment") for target in self.targets]]:
            with self.assertRaises(ValueError):
                contract.validate_request_targets(calls, "GET", self.targets)

    def test_redacted_identity_keeps_literal_path_and_duplicate_indices(self):
        cases = contract.encoded_cases_for("http://127.0.0.1:12345")
        self.assertEqual(cases[0].display, cases[-1].display)
        self.assertIn("%2F", cases[0].display)
        self.assertIn("%2f", cases[1].display)
        for case in cases:
            self.assertNotIn("?", case.display)
            self.assertNotIn("#", case.display)
            self.assertNotIn("private-", case.display)



class TargetDiagnosticGateTests(unittest.TestCase):
    def test_exact_safe_indexed_diagnostic_is_accepted(self):
        result = contract.subprocess.CompletedProcess([], 2, b"", b"target 3: fixed reason\n")
        contract.validate_target_diagnostic(result, 3, "fixed reason")

    def test_wrong_index_exit_output_or_private_details_are_rejected(self):
        for code, out, diag in [
                (0, b"", b"target 3: fixed reason\n"),
                (2, b"unexpected", b"target 3: fixed reason\n"),
                (2, b"", b"target 2: fixed reason\n"),
                (2, b"", b"target 3: fixed reason private-query\n"),
                (2, b"", b"target 3: fixed reason\nextra log\n")]:
            with self.subTest(code=code, out=out, diag=diag):
                with self.assertRaises(ValueError):
                    contract.validate_target_diagnostic(
                        contract.subprocess.CompletedProcess([], code, out, diag), 3, "fixed reason")



class JSONLimitGateTests(unittest.TestCase):
    def records(self):
        return [{"check_index": i, "url": "http://127.0.0.1/body",
                 "state": "MISMATCH" if large else "UP", "json_matches": not large,
                 "json_body_too_large": large, "failure_reasons": ["json"] if large else []}
                for i, large in enumerate((False, True), 1)]

    def output(self, records):
        return b"\n".join(json.dumps(item).encode() for item in records)

    def test_known_false_and_true_are_accepted(self):
        contract.validate_json_limit_records(self.output(self.records()), "http://127.0.0.1/body")

    def test_missing_null_nonbool_and_wrong_observations_are_rejected(self):
        for index, value in [(0, None), (0, 0), (0, True), (1, False), (1, "true")]:
            records = self.records()
            records[index]["json_body_too_large"] = value
            with self.assertRaises(ValueError):
                contract.validate_json_limit_records(self.output(records), "http://127.0.0.1/body")
        records = self.records()
        del records[0]["json_body_too_large"]
        with self.assertRaises(ValueError):
            contract.validate_json_limit_records(self.output(records), "http://127.0.0.1/body")


if __name__ == "__main__":
    unittest.main()
