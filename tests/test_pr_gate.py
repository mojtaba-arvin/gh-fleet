import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "scripts"))
from check_pr_gate import gate_errors


class PullRequestGateTests(unittest.TestCase):
    def test_all_success(self):
        self.assertEqual(gate_errors({
            "BUILD_RESULT": "success",
            "ATTRIBUTION_RESULT": "success",
            "MESSAGE_RESULT": "success",
        }), [])

    def test_failed_skipped_cancelled_and_missing_fail_closed(self):
        for state in ("failure", "skipped", "cancelled", "neutral", ""):
            with self.subTest(state=state):
                errors = gate_errors({
                    "BUILD_RESULT": "success",
                    "ATTRIBUTION_RESULT": "success",
                    "MESSAGE_RESULT": state,
                })
                self.assertTrue(errors)


if __name__ == "__main__":
    unittest.main()
