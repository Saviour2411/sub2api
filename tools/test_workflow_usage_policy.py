"""检查 CI 用量策略，同时保留验证覆盖与发布边界。"""

from pathlib import Path
import unittest

import yaml


WORKFLOWS = Path(__file__).resolve().parents[1] / ".github" / "workflows"
CHECK_WORKFLOWS = ("backend-ci.yml", "security-scan.yml")


def load_workflow(name):
    # BaseLoader 保留 on 键，避免 YAML 1.1 将其解释为布尔值。
    return yaml.load((WORKFLOWS / name).read_text(encoding="utf-8"), Loader=yaml.BaseLoader)


class WorkflowUsagePolicyTests(unittest.TestCase):
    def test_push_only_checks_main(self):
        for name in CHECK_WORKFLOWS:
            with self.subTest(workflow=name):
                self.assertEqual(load_workflow(name)["on"]["push"], {"branches": ["main"]})

    def test_pull_requests_and_manual_checks_remain_unfiltered(self):
        for name in CHECK_WORKFLOWS:
            with self.subTest(workflow=name):
                events = load_workflow(name)["on"]
                self.assertEqual(events["pull_request"], "")
                self.assertEqual(events["workflow_dispatch"], "")

    def test_new_checks_cancel_only_the_same_workflow_and_pr_or_ref(self):
        for name in CHECK_WORKFLOWS:
            with self.subTest(workflow=name):
                self.assertEqual(load_workflow(name).get("concurrency"), {
                    "group": "${{ github.workflow }}-${{ github.event.pull_request.number || github.ref }}",
                    "cancel-in-progress": "true",
                })

    def test_weekly_security_scan_remains_enabled(self):
        self.assertEqual(load_workflow("security-scan.yml")["on"]["schedule"], [
            {"cron": "0 3 * * 1"},
        ])

    def test_existing_check_jobs_and_macos_coverage_remain(self):
        ci = load_workflow("backend-ci.yml")
        self.assertEqual(set(ci["jobs"]), {
            "shell", "test", "stream-race", "frontend", "golangci-lint",
            "lifecycle-race", "redis-inflight", "bluegreen-protocol", "release-helpers",
        })
        self.assertEqual(
            ci["jobs"]["shell"]["runs-on"],
            "${{ github.run_attempt == '1' && 'macos-26-intel' || 'macos-26' }}",
        )
        self.assertEqual(set(load_workflow("security-scan.yml")["jobs"]), {
            "backend-security", "frontend-security",
        })

    def test_release_and_production_workflows_keep_their_boundaries(self):
        release = load_workflow("release.yml")
        self.assertEqual(release["on"]["push"], {"tags": ["v*"]})
        self.assertEqual(release["concurrency"]["cancel-in-progress"], "false")
        for name in ("blue-green-preflight.yml", "legacy-retire.yml"):
            with self.subTest(workflow=name):
                workflow = load_workflow(name)
                self.assertEqual(set(workflow["on"]), {"workflow_dispatch"})
                self.assertNotEqual(workflow.get("concurrency", {}).get("cancel-in-progress"), "true")

    def test_backup_recovery_keeps_race_coverage(self):
        steps = load_workflow("backend-ci.yml")["jobs"]["lifecycle-race"]["steps"]
        commands = "\n".join(step.get("run", "") for step in steps)
        self.assertIn("go test -race -tags=unit", commands)
        self.assertIn("|TestBackup|TestStartBackup'", commands)

    def test_model_quality_database_matches_guarded_migration_version(self):
        jobs = load_workflow("backend-ci.yml")["jobs"]
        job = jobs["test"]
        postgres = "public.ecr.aws/docker/library/postgres:18-alpine"
        self.assertEqual(job["services"]["model-quality-postgres"]["image"], postgres)
        self.assertEqual(jobs["redis-inflight"]["services"]["postgres"]["image"], postgres)
        self.assertEqual(jobs["redis-inflight"]["services"]["redis"]["image"],
                         "public.ecr.aws/docker/library/redis:8.4-alpine")
        integration = next(step for step in job["steps"] if step.get("name") == "Integration tests")
        self.assertEqual(integration["run"], "make test-integration")
        self.assertIn("127.0.0.1:15467/modelquality", integration["env"]["MODEL_QUALITY_TEST_DSN"])

    def test_release_version_exception_is_limited_to_our_tag_push_or_explicit_manual_input(self):
        workflow = load_workflow("release.yml")
        step = next(step for step in workflow["jobs"]["prepare"]["steps"] if step.get("id") == "plan")
        self.assertEqual(step["env"]["ALLOW_VERSION_MISMATCH"],
                         "${{ (github.repository == 'Saviour2411/sub2api' && github.event_name == 'push' && "
                         "startsWith(github.ref, 'refs/tags/v')) || (github.event_name == 'workflow_dispatch' && "
                         "inputs.allow_version_mismatch == true) }}")
        self.assertEqual(workflow["on"]["workflow_dispatch"]["inputs"]["allow_version_mismatch"]["default"], "false")
        self.assertIn('if [[ "$ALLOW_VERSION_MISMATCH" == true ]]; then args+=(--allow-version-mismatch); fi', step["run"])

    def test_release_keeps_version_archive_and_production_gates(self):
        jobs = load_workflow("release.yml")["jobs"]
        self.assertEqual(jobs["sync-version-file"]["needs"], ["prepare", "release"])
        self.assertIn("needs.prepare.outputs.dry_run != 'true'", jobs["sync-version-file"]["if"])
        deploy = jobs["deploy-production"]
        self.assertEqual(deploy["needs"], ["prepare", "release"])
        self.assertEqual(deploy["environment"], "production")
        self.assertEqual(deploy["concurrency"]["cancel-in-progress"], "false")
        self.assertIn("needs.prepare.outputs.dry_run != 'true'", deploy["if"])
        self.assertIn("needs.prepare.outputs.simple != 'true'", deploy["if"])
        self.assertIn("github.event.inputs.deploy_production == 'true'", deploy["if"])


if __name__ == "__main__":
    unittest.main()
