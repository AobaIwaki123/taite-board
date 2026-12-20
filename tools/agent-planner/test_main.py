import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace

import main as harness


class HarnessHardeningTests(unittest.TestCase):
    def test_estimate_cost_includes_thoughts_and_cached_discount(self):
        # 1M uncached input ($0.30) + 1M cached input ($0.03) + 100k output + 100k thoughts (200k * $2.50/M = $0.50)
        cost = harness.estimate_cost_usd(
            input_tokens=2_000_000,
            output_tokens=100_000,
            thoughts_tokens=100_000,
            cached_tokens=1_000_000,
        )
        self.assertAlmostEqual(cost, 0.30 + 0.03 + 0.50, places=6)

    def test_protected_schedule_paths_blocked_by_write_and_edit(self):
        with tempfile.TemporaryDirectory() as tmp:
            orig_repo = harness.REPO_DIR
            try:
                harness.REPO_DIR = Path(tmp)
                target = Path(tmp) / "data/generated/schedule.json"
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_text('{"sessions":[]}', encoding="utf-8")

                w_res = harness.write_file("data/generated/schedule.json", "{}")
                self.assertIn("blocked", w_res)

                e_res = harness.edit_file("data/generated/schedule.json", "[]", "[1]")
                self.assertIn("blocked", e_res)

                ok_res = harness.write_file("internal/foo/bar.go", "package foo\n")
                self.assertTrue(ok_res.startswith("OK:"))
            finally:
                harness.REPO_DIR = orig_repo

    def test_audit_diff_catches_debug_prints_and_large_schedule_edit(self):
        huge_lines = "\n".join(f"+  line {i}" for i in range(60))
        diff = (
            "diff --git a/internal/schedule/add.go b/internal/schedule/add.go\n"
            "+++ b/internal/schedule/add.go\n"
            "+\tfmt.Printf(\"DEBUG: x=%v\\n\", x)\n"
            "diff --git a/data/groups/ribonclock/schedule.json b/data/groups/ribonclock/schedule.json\n"
            "+++ b/data/groups/ribonclock/schedule.json\n"
            f"{huge_lines}\n"
        )
        issues = harness.audit_diff_text(diff)
        self.assertEqual(len(issues), 2)
        self.assertIn("DEBUG", issues[0])
        self.assertIn("schedule.json", issues[1])

    def test_audit_diff_ignores_string_literal_mentioning_debug(self):
        diff = (
            "diff --git a/scripts/qa-agent-review.mjs b/scripts/qa-agent-review.mjs\n"
            "+++ b/scripts/qa-agent-review.mjs\n"
            "+const msg = 'avoid fmt.Printf(\"DEBUG\")';\n"
        )
        self.assertEqual(harness.audit_diff_text(diff), [])

    def test_compact_old_tool_responses_keeps_recent_turns_intact(self):
        def make_tool_msg(name: str, payload: str):
            fr = SimpleNamespace(name=name, response={"result": payload})
            return SimpleNamespace(role="user", parts=[SimpleNamespace(function_response=fr)])

        long_out = "x" * 1000
        msgs = [SimpleNamespace(role="user", parts=[SimpleNamespace(function_response=None)])]
        for i in range(6):
            msgs.append(make_tool_msg(f"read_file_{i}", long_out))

        compacted = harness.compact_old_tool_responses(msgs, keep_recent_turns=4)
        self.assertEqual(compacted, 2)
        # First 2 tool messages compacted
        self.assertTrue(msgs[1].parts[0].function_response.response["result"].startswith("[compacted earlier "))
        self.assertTrue(msgs[2].parts[0].function_response.response["result"].startswith("[compacted earlier "))
        # Last 4 kept full
        for idx in range(3, 7):
            self.assertEqual(len(msgs[idx].parts[0].function_response.response["result"]), 1000)

    def test_create_branch_commit_and_pr_blocks_non_completed_runs(self):
        pr_url, reason = harness.create_branch_commit_and_pr(
            repo="AobaIwaki123/taite-board",
            base_branch="main",
            issue={"number": 999, "title": "test"},
            summary_md="partial",
            footer_md="",
            github_token="dummy",
            stop_reason="budget_limit_reached",
        )
        self.assertIsNone(pr_url)
        self.assertIsNotNone(reason)
        self.assertIn("budget_limit_reached", reason)

    def test_ensure_web_dependencies_runs_npm_ci_only_when_node_modules_missing(self):
        calls = []

        def fake_run(cmd, **kwargs):
            calls.append(cmd)
            return SimpleNamespace(returncode=0, stdout="", stderr="")

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            web = root / "apps" / "web"
            web.mkdir(parents=True)
            (web / "package.json").write_text('{"name":"web"}', encoding="utf-8")

            ok, status = harness.ensure_web_dependencies_if_needed(root, runner=fake_run)
            self.assertTrue(ok)
            self.assertEqual(status, "installed")
            self.assertEqual(len(calls), 1)
            self.assertEqual(calls[0][:4], ["npm", "--prefix", "apps/web", "ci"])

            (web / "node_modules").mkdir()
            ok2, status2 = harness.ensure_web_dependencies_if_needed(root, runner=fake_run)
            self.assertTrue(ok2)
            self.assertEqual(status2, "ok")
            self.assertEqual(len(calls), 1)


if __name__ == "__main__":
    unittest.main()
