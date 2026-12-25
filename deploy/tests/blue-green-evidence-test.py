#!/usr/bin/env python3
"""不访问网络，验证发布证据不能使用错误提交、跳过门禁或未知迁移。"""
import importlib.util
import copy
import json
from pathlib import Path
import sys
import unittest

sys.dont_write_bytecode = True
ROOT = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location("evidence", ROOT/"deploy/blue-green/evidence.py")
e = importlib.util.module_from_spec(spec)
spec.loader.exec_module(e)


class EvidenceTests(unittest.TestCase):
    def test_inflight_proof_binds_reviewed_writers_and_image(self):
        base, sha, image = "a"*40, "b"*40, "app@sha256:"+"1"*64
        tree = "\n".join(f"100644 blob {blob}\t{path}" for path, blob in e.INFLIGHT_V1.items())
        def git(*args):
            if args[0] == "ls-tree":
                return tree
            self.assertEqual(args[0], "grep")
            return args[4]+":backend/internal/repository/billing_inflight_cache.go"
        proof = e.inflight_evidence(base, sha, image, git)
        self.assertEqual({"name":"billing_inflight_aggregate_v1", "base":base, "sha":sha, "image":image},
                         proof["inflight_protocol"])
        for commit in (base, sha):
            for operation in ("ls-tree", "grep"):
                def changed(*args):
                    if args[0] == operation and commit in args:
                        return git(*args) + "\nunknown"
                    return git(*args)
                with self.subTest(commit=commit, operation=operation):
                    self.assertEqual({}, e.inflight_evidence(base, sha, image, changed))

    def test_image257_fixed_upgrade(self):
        base, sha = e.IMAGE257_BASE, "b"*40
        self.assertEqual("e0f4be71c6933995988cc9bfbb0fdd8fa14dd261", base)
        approvals = json.loads((ROOT/e.APPROVALS_PATH).read_text(encoding="utf-8"))["approvals"]
        approval, = [a for a in approvals if a.get("profile") == e.IMAGE257_PROFILE]
        path, schema = approval["path"], e.IMAGE257_SCHEMA["path"]
        # 使用固定旧版夹具，后续分组字段变更不能改变这次历史升级的边界。
        old = (ROOT/"deploy/tests/fixtures/group-ultrafast-251.go.txt").read_text(encoding="utf-8")
        start = old.index('\t\tfield.Float("image_price_4k")')
        end = old.index('\t\tfield.Float("batch_image_discount_multiplier")', start)
        new = old[:end]+old[start:end].replace("image_price_4k", "image_price_8k")+old[end:]
        values = {"diff": "M\t"+schema+"\nA\t"+path, base+":"+schema: old, sha+":"+schema: new,
                  sha+":"+path: (ROOT/path).read_text(encoding="utf-8")}
        for item in approval["legacy_contracts"]:
            values[base+":"+item["path"]] = "旧版："+item["path"]
            item["checksum"] = e.checksum(values[base+":"+item["path"]])

        def git(*args):
            if args[0] == "diff":
                return values["diff"]
            if args[0] == "show" and args[1] == sha+":"+e.APPROVALS_PATH:
                return json.dumps({"version":1, "approvals":[approval]})
            return values[args[1]] if args[0] == "show" else ""

        result = e.migration_evidence(base, sha, git)
        self.assertEqual("expand", result["migration_class"])
        self.assertTrue(result["rollback_compatible"])
        self.assertEqual([{"filename":e.IMAGE257_FILE, "profile":e.IMAGE257_PROFILE, "checksum":approval["checksum"]}],
                         result["migration_policy"]["migrations"])
        with self.assertRaises(RuntimeError):
            e.migration_evidence("c"*40, sha, git)
        with self.assertRaises(RuntimeError):
            e.additive_column(values[sha+":"+path])
        for key, original in values.items():
            values[key] += "\nA\tbackend/migrations/999_extra.sql"
            with self.subTest(key=key), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)
            values[key] = original
        for diff in ("A\t"+path, "M\t"+schema, "M\t"+schema+"\nM\t"+path):
            original, values["diff"] = values["diff"], diff
            with self.subTest(diff=diff), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)
            values["diff"] = original
        original = approval.pop("schema_change")
        with self.assertRaises(RuntimeError):
            e.migration_evidence(base, sha, git)
        approval["schema_change"] = original
        approval["legacy_contracts"].pop()
        with self.assertRaises(RuntimeError):
            e.migration_evidence(base, sha, git)

    def test_image258_only_accepts_fixed_constraint_upgrade(self):
        approvals = json.loads((ROOT/e.APPROVALS_PATH).read_text(encoding="utf-8"))["approvals"]
        approval, = [item for item in approvals if item.get("profile") == e.IMAGE258_PROFILE]
        base, sha = e.IMAGE258_BASE, "b"*40
        path = approval["path"]
        values = {"diff": "A\t"+path, sha+":"+path: (ROOT/path).read_text(encoding="utf-8")}
        for contract in approval["legacy_contracts"]:
            key = base+":"+contract["path"]
            values[key] = "production v0.1.287 contract: "+contract["path"]
            contract["checksum"] = e.checksum(values[key])

        def git(*args):
            if args[0] == "diff":
                return values["diff"]
            if args[0] == "show" and args[1] == sha+":"+e.APPROVALS_PATH:
                return json.dumps({"version":1, "approvals":[approval]})
            return values[args[1]] if args[0] == "show" else ""

        result = e.migration_evidence(base, sha, git)
        self.assertEqual("expand", result["migration_class"])
        self.assertTrue(result["rollback_compatible"])
        self.assertEqual([{"filename":e.IMAGE258_FILE, "profile":e.IMAGE258_PROFILE,
                           "checksum":approval["checksum"]}], result["migration_policy"]["migrations"])
        with self.assertRaises(RuntimeError):
            e.migration_evidence("c"*40, sha, git)
        for diff in ("A\t"+path+"\nA\tbackend/migrations/999_extra.sql", "M\t"+path):
            original, values["diff"] = values["diff"], diff
            with self.subTest(diff=diff), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)
            values["diff"] = original
        original_profile = approval["profile"]
        approval["profile"] = "unknown-profile"
        with self.assertRaises(RuntimeError):
            e.migration_evidence(base, sha, git)
        approval["profile"] = original_profile
        removed_contract = approval["legacy_contracts"].pop()
        with self.assertRaises(RuntimeError):
            e.migration_evidence(base, sha, git)
        approval["legacy_contracts"].append(removed_contract)
        original_sql = values[sha+":"+path]
        values[sha+":"+path] = original_sql+"\n-- changed"
        with self.assertRaises(RuntimeError):
            e.migration_evidence(base, sha, git)
        values[sha+":"+path] = original_sql

    def test_reseller254_only_accepts_reviewed_upgrade(self):
        approval = copy.deepcopy(next(a for a in json.loads((ROOT/e.APPROVALS_PATH).read_text())["approvals"]
                                      if a.get("profile") == e.RESELLER254_PROFILE))
        base, sha = e.RESELLER254_BASE, "b"*40
        diff = "A\t"+approval["path"]
        values = {sha+":"+approval["path"]: (ROOT/approval["path"]).read_text(), "diff":diff}
        for item in approval["legacy_contracts"]:
            key = base+":"+item["path"]
            values[key] = "原版本："+item["path"]
            item["checksum"] = e.checksum(values[key])
        def git(*args):
            if args[0] == "diff": return values["diff"]
            if args[0] == "show" and args[1] == sha+":"+e.APPROVALS_PATH:
                return json.dumps({"version":1,"approvals":[approval]})
            if args[0] == "show": return values[args[1]]
            return ""
        result = e.migration_evidence(base, sha, git)
        self.assertEqual("expand", result["migration_class"])
        self.assertEqual([{"filename":e.RESELLER254_FILE,"profile":e.RESELLER254_PROFILE,"checksum":approval["checksum"]}],
                         result["migration_policy"]["migrations"])
        with self.assertRaises(RuntimeError): e.migration_evidence("c"*40, sha, git)
        for key in values:
            original = values[key]
            values[key] += "\nA\tbackend/migrations/999_extra.sql"
            with self.subTest(key=key), self.assertRaises(RuntimeError): e.migration_evidence(base,sha,git)
            values[key] = original
        approval["legacy_contracts"].pop()
        with self.assertRaises(RuntimeError): e.migration_evidence(base,sha,git)

    def test_reseller255_only_accepts_reviewed_upgrade(self):
        approval = copy.deepcopy(next(a for a in json.loads((ROOT/e.APPROVALS_PATH).read_text())["approvals"]
                                      if a.get("profile") == e.RESELLER255_PROFILE))
        base, sha = e.RESELLER255_BASE, "b"*40
        diff = "A\t"+approval["path"]
        values = {sha+":"+approval["path"]: (ROOT/approval["path"]).read_text(), "diff":diff}
        for item in approval["legacy_contracts"]:
            key = base+":"+item["path"]
            values[key] = "原版本："+item["path"]
            item["checksum"] = e.checksum(values[key])
        def git(*args):
            if args[0] == "diff": return values["diff"]
            if args[0] == "show" and args[1] == sha+":"+e.APPROVALS_PATH:
                return json.dumps({"version":1,"approvals":[approval]})
            if args[0] == "show": return values[args[1]]
            return ""
        result = e.migration_evidence(base, sha, git)
        self.assertEqual("expand", result["migration_class"])
        self.assertEqual([{"filename":e.RESELLER255_FILE,"profile":e.RESELLER255_PROFILE,"checksum":approval["checksum"]}],
                         result["migration_policy"]["migrations"])
        with self.assertRaises(RuntimeError): e.migration_evidence("c"*40, sha, git)
        for key in values:
            original = values[key]
            values[key] += "\nA\tbackend/migrations/999_extra.sql"
            with self.subTest(key=key), self.assertRaises(RuntimeError): e.migration_evidence(base,sha,git)
            values[key] = original
        approval["legacy_contracts"].pop()
        with self.assertRaises(RuntimeError): e.migration_evidence(base,sha,git)

    def test_reseller256_approval_targets_deployed_v0283(self):
        # 生产运行的是 v0.1.283 标签指向的提交，版本回写和运维归档均未进入旧镜像。
        base = "fea17831a7d89693915b66475b9dfd19637c744d"
        path = "backend/migrations/256_reseller_settlement_binding.sql"
        approvals = json.loads((ROOT/e.APPROVALS_PATH).read_text(encoding="utf-8"))["approvals"]
        entries = [a for a in approvals if a["path"] == path]
        self.assertEqual([base], [a["compatible_from"] for a in entries])
        self.assertEqual({"table": "reseller_settlements", "column": "binding_id", "data_type": "bigint"},
                         entries[0]["column"])
        self.assertCountEqual([item["path"] for item in entries[0]["legacy_contracts"]], [
            "backend/internal/service/reseller.go",
            "backend/internal/service/reseller_settlement.go",
            "backend/internal/service/reseller_reports.go",
        ])

    def monitor243_fixture(self):
        approval = copy.deepcopy(next(item for item in json.loads((ROOT/e.APPROVALS_PATH).read_text())["approvals"]
                                      if item.get("profile") == e.MONITOR243_PROFILE))
        base, sha = e.MONITOR243_BASE, "b"*40
        values = {sha+":"+approval["path"]: (ROOT/approval["path"]).read_text()}
        for item in e.MONITOR243_SCHEMAS:
            current = (ROOT/item["path"]).read_text()
            values[sha+":"+item["path"]] = current
            values[base+":"+item["path"]] = current.replace(', "ollama_cloud")', ')')
        for item in approval["legacy_contracts"]:
            values[base+":"+item["path"]] = "已审查的旧契约：" + item["path"]
            item["checksum"] = e.checksum(values[base+":"+item["path"]])
        values["diff"] = "\n".join(["A\t"+approval["path"], *["M\t"+item["path"] for item in e.MONITOR243_SCHEMAS]])
        values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version":1,"approvals":[approval]})
        def git(*args):
            if args[0] == "diff": return values["diff"]
            if args[0] == "show": return values[args[1]]
            return ""
        return base, sha, approval, values, git

    def test_monitor243_exact_scope_and_legacy_contracts(self):
        base, sha, approval, values, git = self.monitor243_fixture()
        result = e.migration_evidence(base, sha, git)
        self.assertEqual("expand", result["migration_class"])
        self.assertEqual([{ "filename":e.MONITOR243_FILE,"checksum":approval["checksum"],"profile":e.MONITOR243_PROFILE}],
                         result["migration_policy"]["migrations"])
        for key in [sha+":"+approval["path"], *[ref+":"+item["path"] for item in e.MONITOR243_SCHEMAS for ref in (base,sha)],
                    *[base+":"+item["path"] for item in approval["legacy_contracts"]]]:
            original = values[key]
            values[key] += "\n// 未审查变化"
            with self.subTest(key=key), self.assertRaises(RuntimeError): e.migration_evidence(base,sha,git)
            values[key] = original
        original = values["diff"]
        for change in (original+"\nA\tbackend/migrations/999_other.sql", original+"\nM\tbackend/ent/schema/account.go",
                       original.replace("A\t"+approval["path"],"M\t"+approval["path"]),
                       original.replace("M\t"+e.MONITOR243_SCHEMAS[1]["path"],"")):
            values["diff"] = change
            with self.assertRaises(RuntimeError): e.migration_evidence(base,sha,git)
        values["diff"] = original
        for field, value in (("compatible_from","c"*40),("schema_changes",[]),("legacy_contracts",approval["legacy_contracts"][:-1]),
                             ("checksum","0"*64),("profile","other")):
            values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version":1,"approvals":[dict(approval,**{field:value})]})
            with self.subTest(field=field), self.assertRaises(RuntimeError): e.migration_evidence(base,sha,git)
        values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version":1,"approvals":[approval,approval]})
        with self.assertRaises(RuntimeError): e.migration_evidence(base,sha,git)

    def test_ultrafast252_exact_baseline_contracts_and_migration(self):
        approval = next(item for item in json.loads((ROOT/e.APPROVALS_PATH).read_text())["approvals"]
                        if item.get("profile") == e.ULTRAFAST252_PROFILE)
        base, sha = e.ULTRAFAST252_BASE, "b"*40
        path = "backend/migrations/"+e.ULTRAFAST252_FILE
        for contract in approval["legacy_contracts"]:
            contract["checksum"] = e.checksum("旧版契约")
        approvals = {"version":1, "approvals":[approval]}
        values = {"diff":"A\t"+path, sha+":"+path:(ROOT/path).read_text()}
        def git(*args):
            if args[0] == "diff": return values["diff"]
            if args[0] == "show" and args[1] == sha+":"+e.APPROVALS_PATH: return json.dumps(approvals)
            if args[0] == "show": return values.get(args[1], "旧版契约")
            return ""
        self.assertEqual("expand", e.migration_evidence(base,sha,git)["migration_class"])
        with self.assertRaisesRegex(RuntimeError, "v0.1.269"):
            e.migration_evidence("c"*40,sha,git)
        for extra in ("A\tbackend/migrations/999_other.sql", "M\tbackend/ent/schema/group.go",
                      "M\tbackend/migrations/250_openai_cache_write_ttl.sql"):
            values["diff"] = "A\t"+path+"\n"+extra
            with self.assertRaises(RuntimeError): e.migration_evidence(base,sha,git)
        values["diff"] = "A\t"+path
        original = copy.deepcopy(approval)
        for field, value in (("checksum","0"*64), ("legacy_contracts",approval["legacy_contracts"][:-1]),
                             ("profile","other"), ("compatible_from","c"*40)):
            approvals["approvals"] = [dict(original, **{field:value})]
            with self.assertRaises(RuntimeError): e.migration_evidence(base,sha,git)
        approvals["approvals"] = [original, original]
        with self.assertRaises(RuntimeError): e.migration_evidence(base,sha,git)
        approvals["approvals"] = [original]
        values[base+":"+original["legacy_contracts"][0]["path"]] = "契约变化"
        with self.assertRaises(RuntimeError): e.migration_evidence(base,sha,git)

    def run_record(self, **changes):
        return dict({"id": 1, "head_sha": "a"*40, "event": "push", "status": "completed", "conclusion": "success", "html_url": "test", "run_attempt": 2}, **changes)

    def test_exact_sha_complete_jobs_and_attempt(self):
        run = self.run_record()
        jobs = lambda _: [{"name": "test", "conclusion": "success"}]
        result = e.checked_run([run, self.run_record(id=2, status="in_progress", conclusion=None)], "a"*40, {"test"}, jobs)
        self.assertEqual(1, result["run_id"])
        self.assertEqual(2, result["attempt"])
        for change in ({"head_sha":"b"*40}, {"conclusion":"failure"}, {"event":"pull_request"}):
            with self.assertRaises(RuntimeError):
                e.checked_run([self.run_record(**change)], "a"*40, {"test"}, jobs)
        for conclusion in ("skipped", "cancelled", "failure"):
            with self.assertRaises(RuntimeError):
                e.checked_run([run], "a"*40, {"test"}, lambda _: [{"name":"test", "conclusion":conclusion}])
        with self.assertRaises(RuntimeError):
            e.checked_run([run], "a"*40, {"test", "race"}, jobs)

    def test_inflight_redis_check_is_required_for_release(self):
        required = e.REQUIRED["backend-ci.yml"]
        self.assertIn("redis-inflight", required)
        run = self.run_record()
        other = [{"name": name, "conclusion": "success"} for name in required if name != "redis-inflight"]
        for conclusion in (None, "skipped", "cancelled", "failure"):
            with self.subTest(conclusion=conclusion):
                jobs = other + ([{"name":"redis-inflight", "conclusion":conclusion}] if conclusion else [])
                with self.assertRaises(RuntimeError):
                    e.checked_run([run], "a"*40, required, lambda _: jobs)
        jobs = other + [{"name":"redis-inflight", "conclusion":"success"}]
        self.assertIn("redis-inflight", e.checked_run([run], "a"*40, required, lambda _: jobs)["jobs"])

    def test_migration_changes_fail_closed(self):
        base, sha = "a"*40, "b"*40
        self.assertEqual("none", e.migration_evidence(base, sha, lambda *args: "")["migration_class"])
        with self.assertRaisesRegex(RuntimeError, "迁移"):
            e.migration_evidence(base, sha, lambda *args: "schema.sql" if args[0] == "diff" else "")

    def expansion_fixture(self):
        base, sha = "a"*40, "b"*40
        path = "backend/migrations/999_test.sql"
        content = "-- 审核来源\nALTER TABLE logs ADD COLUMN IF NOT EXISTS meta JSONB;"
        source = "backend/internal/repository/logs.go"
        approval = {"compatible_from":base, "path":path, "checksum":e.checksum(content),
                    "column":{"table":"logs", "column":"meta", "data_type":"jsonb"},
                    "legacy_contracts":[{"path":source, "checksum":e.checksum("旧版明确列名读写")}]}
        values = {"diff":"A\t"+path, sha+":"+path:content,
                  sha+":"+e.APPROVALS_PATH:json.dumps({"version":1,"approvals":[approval]}),
                  base+":"+source:"旧版明确列名读写"}
        def git(*args):
            if args[0] == "diff":
                return values["diff"]
            if args[0] == "show":
                return values[args[1]]
            return ""
        return base, sha, path, approval, values, git

    def test_reviewed_nullable_expansion_is_bound_to_runtime_policy(self):
        base, sha, path, _, values, git = self.expansion_fixture()
        values["diff"] += "\nA\tbackend/migrations/999_test_test.go"
        result = e.migration_evidence(base, sha, git)
        self.assertEqual("expand", result["migration_class"])
        self.assertTrue(result["rollback_compatible"])
        self.assertEqual(base, result["compatible_from"])
        entry = result["migration_policy"]["migrations"][0]
        self.assertEqual("999_test.sql", entry["filename"])
        self.assertEqual(e.checksum(values[sha+":"+path]), entry["checksum"])

    def test_approval_cannot_cover_other_baselines_files_or_old_code(self):
        base, sha, path, original, values, git = self.expansion_fixture()
        for field, value in (("compatible_from","c"*40), ("checksum","0"*64),
                             ("column",{"table":"other"}), ("legacy_contracts",[])):
            with self.subTest(field=field):
                approval = dict(original, **{field:value})
                values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version":1,"approvals":[approval]})
                with self.assertRaises(RuntimeError):
                    e.migration_evidence(base, sha, git)
        approval = copy.deepcopy(original)
        approval["legacy_contracts"][0]["checksum"] = "0"*64
        values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version":1,"approvals":[approval]})
        with self.assertRaisesRegex(RuntimeError, "旧版读写"):
            e.migration_evidence(base, sha, git)

    def test_rejects_history_schema_deletion_and_ambiguous_sql(self):
        base, sha, path, _, values, git = self.expansion_fixture()
        for diff in ("M\t"+path, "D\t"+path, "A\tbackend/ent/schema/log.go", "A\tbackend/migrations/migrations.go"):
            values["diff"] = diff
            with self.subTest(diff=diff), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)
        for sql in ("ALTER TABLE logs DROP COLUMN meta;", "ALTER TABLE logs ADD COLUMN IF NOT EXISTS meta JSONB NOT NULL;",
                    "ALTER TABLE logs ADD COLUMN IF NOT EXISTS meta JSONB DEFAULT NULL;",
                    "ALTER TABLE logs ADD COLUMN IF NOT EXISTS meta TEXT REFERENCES other(id);",
                    "ALTER TABLE logs ADD COLUMN IF NOT EXISTS meta JSONB; DELETE FROM logs;",
                    "ALTER TABLE logs ADD COLUMN IF NOT EXISTS meta custom_domain;",
                    "ALTER TABLE logs ADD COLUMN IF NOT EXISTS meta JSONB /* comment */;",
                    "ALTER TABLE logs ADD COLUMN IF NOT EXISTS meta JSONB, ADD COLUMN other TEXT;",
                    "ALTER TABLE public.logs ADD COLUMN IF NOT EXISTS meta JSONB;"):
            with self.subTest(sql=sql), self.assertRaises(RuntimeError):
                e.additive_column(sql)

    def test_repository_approval_matches_immutable_sql(self):
        approvals = json.loads((ROOT/e.APPROVALS_PATH).read_text())
        for entry in approvals["approvals"]:
            content = (ROOT/entry["path"]).read_text()
            self.assertEqual(entry["checksum"],e.checksum(content))
            if "profile" in entry:
                self.assertEqual((entry["profile"], entry["checksum"]), e.SPECIAL_MIGRATIONS[Path(entry["path"]).name])
            else:
                self.assertEqual(entry["column"],e.additive_column(content))

    def platform_schema_fixture(self):
        # 241 专项绑定固定历史版本，不能随当前平台目录或 schema 漂移。
        schema = (ROOT/"deploy/tests/fixtures/user-platform-quota-241.go.txt").read_text()
        old_schema = schema.replace('"opencode_go", "typesafe":', '"opencode_go":')
        self.assertEqual(e.PLATFORM_SCHEMA["to_checksum"], e.checksum(schema))
        self.assertEqual(e.PLATFORM_SCHEMA["from_checksum"], e.checksum(old_schema))
        return old_schema, schema

    def test_special_profiles_require_exact_baseline_code_and_content(self):
        approvals = json.loads((ROOT/e.APPROVALS_PATH).read_text())
        for approval in approvals["approvals"]:
            if "profile" not in approval:
                continue
            if approval["profile"] in (
                "platform-guarded-242-v1", e.UPSTREAM216_PROFILE, e.RELEASE260_PROFILE,
                e.IMAGE248_PROFILE, e.CACHE250_PROFILE, e.ROLLUP251_PROFILE, e.MONITOR243_PROFILE,
                e.IMAGE257_PROFILE, e.IMAGE258_PROFILE,
            ):
                # 关联多个结构或迁移的审批边界在专用夹具中验证。
                continue
            for contract in approval["legacy_contracts"]:
                contract["checksum"] = e.checksum("旧版契约")
            old_schema, schema = self.platform_schema_fixture()
            for contract in approval["legacy_contracts"]:
                if contract["path"] == e.PLATFORM_SCHEMA["path"]:
                    contract["checksum"] = e.checksum(old_schema)
            base, sha = approval["compatible_from"], "b"*40
            path = approval["path"]
            content = (ROOT/path).read_text()
            def git(*args):
                if args[0] == "diff":
                    return "A\t"+path + ("\nM\t"+e.PLATFORM_SCHEMA["path"] if approval["profile"] == "platform-guarded-241-v1" else "")
                if args[0] == "show" and args[1] == base+":"+e.PLATFORM_SCHEMA["path"]: return old_schema
                if args[0] == "show" and args[1] == sha+":"+e.PLATFORM_SCHEMA["path"]: return schema
                if args[0] == "show" and args[1] == sha+":"+path: return content
                if args[0] == "show" and args[1] == sha+":"+e.APPROVALS_PATH: return json.dumps(approvals)
                return "旧版契约" if args[0] == "show" else ""
            result = e.migration_evidence(base, sha, git)
            self.assertEqual(approval["profile"],result["migration_policy"]["migrations"][0]["profile"])
            content += "\n-- 未经批准的变化"
            with self.assertRaisesRegex(RuntimeError, "固定 SQL"):
                e.migration_evidence(base, sha, git)

    def test_platform_schema_requires_exact_pair_and_approval(self):
        approvals = json.loads((ROOT/e.APPROVALS_PATH).read_text())
        approval = next(item for item in approvals["approvals"] if item.get("profile") == "platform-guarded-241-v1")
        base, sha = approval["compatible_from"], "b"*40
        path, schema_path = approval["path"], e.PLATFORM_SCHEMA["path"]
        old_schema, schema = self.platform_schema_fixture()
        for contract in approval["legacy_contracts"]:
            contract["checksum"] = e.checksum(old_schema if contract["path"] == schema_path else "旧版契约")
        values = {"diff":"A\t"+path+"\nM\t"+schema_path, base+":"+schema_path:old_schema,
                  sha+":"+schema_path:schema, sha+":"+path:(ROOT/path).read_text(),
                  sha+":"+e.APPROVALS_PATH:json.dumps(approvals)}
        def git(*args):
            return values["diff"] if args[0] == "diff" else values.get(args[1], "旧版契约") if args[0] == "show" else ""
        self.assertEqual("expand", e.migration_evidence(base,sha,git)["migration_class"])
        for key, value in (("diff","M\t"+schema_path), ("diff","A\t"+path),
                           (sha+":"+schema_path,schema+"\n// 未经批准"), (base+":"+schema_path,old_schema+"\n// 基线漂移")):
            previous = values[key]
            values[key] = value
            with self.subTest(key=key), self.assertRaises(RuntimeError):
                e.migration_evidence(base,sha,git)
            values[key] = previous
        approval.pop("schema_change")
        values[sha+":"+e.APPROVALS_PATH] = json.dumps(approvals)
        with self.assertRaisesRegex(RuntimeError,"固定Ent"):
            e.migration_evidence(base,sha,git)

    def test_242_platform_constraint_removal_without_schema_pair_remains_blocked(self):
        base, sha = "a"*40, "b"*40
        path = "backend/migrations/242_drop_platform_check_constraints.sql"
        content = (ROOT/path).read_text()
        def git(*args):
            if args[0] == "diff":
                return "A\t"+path
            if args[0] == "show" and args[1] == sha+":"+path:
                return content
            return ""
        with self.assertRaisesRegex(RuntimeError, "两处固定Ent"):
            e.migration_evidence(base, sha, git)

    def platform242_fixture(self):
        approval = copy.deepcopy(next(item for item in json.loads((ROOT/e.APPROVALS_PATH).read_text())["approvals"]
                                     if item.get("profile") == "platform-guarded-242-v1"))
        base, sha = approval["compatible_from"], "b"*40
        fixtures = ("user-platform-quota-241.go.txt", "composite-model-route-242.go.txt")
        values = {sha+":"+approval["path"]: (ROOT/approval["path"]).read_text()}
        for item, fixture in zip(e.PLATFORM242_SCHEMAS, fixtures):
            values[base+":"+item["path"]] = (ROOT/"deploy/tests/fixtures"/fixture).read_text()
            values[sha+":"+item["path"]] = (ROOT/item["path"]).read_text()
        approval["legacy_contracts"] = [{"path":item["path"], "checksum":item["from_checksum"]} for item in e.PLATFORM242_SCHEMAS]
        values["diff"] = "\n".join(["A\t"+approval["path"], *["M\t"+item["path"] for item in e.PLATFORM242_SCHEMAS]])
        values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version":1, "approvals":[approval]})
        def git(*args):
            if args[0] == "diff": return values["diff"]
            if args[0] == "show": return values[args[1]]
            return ""
        return base, sha, approval, values, git

    def test_242_fixed_schema_pair_and_approval(self):
        base, sha, approval, values, git = self.platform242_fixture()
        result = e.migration_evidence(base, sha, git)
        self.assertEqual("expand", result["migration_class"])
        self.assertEqual([{"filename":Path(approval["path"]).name,"checksum":approval["checksum"],"profile":approval["profile"]}], result["migration_policy"]["migrations"])
        for key in [sha+":"+approval["path"], *[ref+":"+item["path"] for item in e.PLATFORM242_SCHEMAS for ref in (base,sha)]]:
            original = values[key]
            values[key] += "\n// 未经审批的改变"
            with self.subTest(key=key), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)
            values[key] = original

    def test_242_does_not_allow_other_baseline_schema_or_incomplete_approval(self):
        base, sha, original, values, git = self.platform242_fixture()
        for field, value in (("compatible_from","c"*40),("schema_changes",[]),("checksum","0"*64),("legacy_contracts",[])):
            values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version":1,"approvals":[dict(original, **{field:value})]})
            with self.subTest(field=field), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)
        values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version":1,"approvals":[original]})
        before = values["diff"]
        for diff in (before.replace("M\t"+e.PLATFORM242_SCHEMAS[1]["path"],""), before+"\nM\tbackend/ent/schema/account.go",
                     before.replace("A\t"+original["path"], "M\t"+original["path"])):
            values["diff"] = diff
            with self.subTest(diff=diff), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)


    def upstream216_fixture(self):
        base, sha = e.UPSTREAM216_BASE, "b" * 40
        approvals = [item for item in json.loads((ROOT/e.APPROVALS_PATH).read_text())["approvals"]
                     if item.get("profile") == e.UPSTREAM216_PROFILE]
        schema = (ROOT/"deploy/tests/fixtures/group-i18n-216.go.txt").read_text()
        lines = schema.splitlines(keepends=True)
        start = next(i for i, line in enumerate(lines) if "added by migration 242" in line)
        old_schema = "".join(lines[:start] + lines[start+5:])
        self.assertEqual(e.UPSTREAM216_SCHEMA["from_checksum"], e.checksum(old_schema))
        self.assertEqual(e.UPSTREAM216_SCHEMA["to_checksum"], e.checksum(schema))
        values = {"diff": "\n".join("A\tbackend/migrations/"+name for name in e.UPSTREAM216_FILES)
                  + "\nM\t"+e.UPSTREAM216_SCHEMA["path"],
                  base+":"+e.UPSTREAM216_SCHEMA["path"]: old_schema,
                  sha+":"+e.UPSTREAM216_SCHEMA["path"]: schema}
        for approval in approvals:
            values[sha+":"+approval["path"]] = (ROOT/approval["path"]).read_text()
            for contract in approval["legacy_contracts"]:
                content = old_schema if contract["path"] == e.UPSTREAM216_SCHEMA["path"] else "固定旧版读写实现"
                contract["checksum"] = e.checksum(content)
                values[base+":"+contract["path"]] = content
        values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version": 1, "approvals": approvals})
        def git(*args):
            return values["diff"] if args[0] == "diff" else values[args[1]] if args[0] == "show" else ""
        return base, sha, approvals, values, git

    def test_216_binds_all_four_original_migrations_and_group_schema(self):
        base, sha, _, values, git = self.upstream216_fixture()
        result = e.migration_evidence(base, sha, git)
        self.assertEqual("expand", result["migration_class"])
        self.assertEqual(set(e.UPSTREAM216_FILES), {item["filename"] for item in result["migration_policy"]["migrations"]})
        for name in e.UPSTREAM216_FILES:
            original = values["diff"]
            values["diff"] = original.replace("A\tbackend/migrations/"+name, "M\tbackend/migrations/"+name)
            with self.subTest(name=name), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)
            values["diff"] = original
        with self.assertRaises(RuntimeError):
            e.migration_evidence("c"*40, sha, git)

    def test_216_rejects_incomplete_approval_and_code_or_schema_drift(self):
        base, sha, approvals, values, git = self.upstream216_fixture()
        for key in (base+":"+e.UPSTREAM216_SCHEMA["path"], sha+":"+e.UPSTREAM216_SCHEMA["path"],
                    sha+":"+approvals[0]["path"], base+":"+approvals[0]["legacy_contracts"][-1]["path"]):
            original = values[key]
            values[key] += "\n未经审查的变化"
            with self.subTest(key=key), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)
            values[key] = original
        for changed in (approvals[1:], [dict(item, schema_change={}) for item in approvals]):
            values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version": 1, "approvals": changed})
            with self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)


    def model_quality_fixture(self):
        base, sha = e.MODEL_QUALITY_BASE, "b" * 40
        approval = next(item for item in json.loads((ROOT/e.APPROVALS_PATH).read_text())["approvals"]
                        if item.get("profile") == e.MODEL_QUALITY_PROFILE)
        values = {"diff": "A\t"+approval["path"], sha+":"+approval["path"]: (ROOT/approval["path"]).read_text()}
        for contract in approval["legacy_contracts"]:
            contract["checksum"] = e.checksum("旧版按键设置读写")
            values[base+":"+contract["path"]] = "旧版按键设置读写"
        values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version": 1, "approvals": [approval]})
        def git(*args):
            return values["diff"] if args[0] == "diff" else values[args[1]] if args[0] == "show" else ""
        return base, sha, approval, values, git

    def test_model_quality_binds_fixed_sql_base_and_only_migration(self):
        base, sha, approval, values, git = self.model_quality_fixture()
        result = e.migration_evidence(base, sha, git)
        self.assertEqual("expand", result["migration_class"])
        self.assertEqual(e.MODEL_QUALITY_PROFILE, result["migration_policy"]["migrations"][0]["profile"])
        for diff in ("M\t"+approval["path"], values["diff"]+"\nA\tbackend/migrations/999_other.sql",
                     values["diff"]+"\nM\tbackend/ent/schema/setting.go"):
            with self.subTest(diff=diff), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, lambda *args: diff if args[0] == "diff" else git(*args))
        with self.assertRaises(RuntimeError):
            e.migration_evidence("c"*40, sha, git)

    def test_model_quality_rejects_sql_approval_and_legacy_drift(self):
        base, sha, approval, values, git = self.model_quality_fixture()
        for key in (sha+":"+approval["path"], base+":"+approval["legacy_contracts"][0]["path"]):
            before = values[key]
            values[key] += "\n未审查的变化"
            with self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)
            values[key] = before
        for change in ({"legacy_contracts": []}, {"compatible_from": "c"*40}, {"profile": "unknown"}):
            values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version": 1, "approvals": [dict(approval, **change)]})
            with self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)


    def release260_fixture(self):
        base, sha = e.RELEASE260_BASE, "b" * 40
        approvals = [item for item in json.loads((ROOT/e.APPROVALS_PATH).read_text())["approvals"]
                     if item.get("profile") == e.RELEASE260_PROFILE]
        values = {"diff": "\n".join("A\tbackend/migrations/"+name for name in e.RELEASE260_FILES)}
        for approval in approvals:
            values[sha+":"+approval["path"]] = (ROOT/approval["path"]).read_text()
            for contract in approval["legacy_contracts"]:
                contract["checksum"] = e.checksum("固定旧版读写与软删除")
                values[base+":"+contract["path"]] = "固定旧版读写与软删除"
        values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version": 1, "approvals": approvals})
        def git(*args):
            return values["diff"] if args[0] == "diff" else values[args[1]] if args[0] == "show" else ""
        return base, sha, approvals, values, git

    def test_260_binds_both_original_migrations_and_exact_production_base(self):
        base, sha, approvals, values, git = self.release260_fixture()
        result = e.migration_evidence(base, sha, git)
        self.assertEqual("expand", result["migration_class"])
        self.assertEqual(set(e.RELEASE260_FILES), {item["filename"] for item in result["migration_policy"]["migrations"]})
        original = values["diff"]
        for diff in (original.splitlines()[0], original.replace("A\t", "M\t", 1),
                     original+"\nA\tbackend/migrations/999_unknown.sql", original+"\nM\tbackend/ent/schema/group.go"):
            values["diff"] = diff
            with self.subTest(diff=diff), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)
        values["diff"] = original
        with self.assertRaises(RuntimeError):
            e.migration_evidence("c"*40, sha, git)
        values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version": 1, "approvals": approvals[:1]})
        with self.assertRaises(RuntimeError):
            e.migration_evidence(base, sha, git)

    def test_260_rejects_sql_legacy_and_approval_drift(self):
        base, sha, approvals, values, git = self.release260_fixture()
        for approval in approvals:
            for key in (sha+":"+approval["path"], base+":"+approval["legacy_contracts"][0]["path"]):
                original = values[key]
                values[key] += "\n未经审查的变化"
                with self.subTest(key=key), self.assertRaises(RuntimeError):
                    e.migration_evidence(base, sha, git)
                values[key] = original
        for changed in (approvals+approvals[:1], [dict(item, legacy_contracts=[]) for item in approvals],
                        [dict(item, profile="unknown") for item in approvals]):
            values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version": 1, "approvals": changed})
            with self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)


    def image248_fixture(self):
        base, sha = e.IMAGE248_BASE, "b" * 40
        approval = copy.deepcopy(next(item for item in json.loads((ROOT/e.APPROVALS_PATH).read_text())["approvals"]
                                      if item.get("profile") == e.IMAGE248_PROFILE))
        values = {"diff": "A\t"+approval["path"]+"\nM\t"+e.IMAGE248_SCHEMA["path"],
                  sha+":"+approval["path"]: (ROOT/approval["path"]).read_text(),
                  base+":"+e.IMAGE248_SCHEMA["path"]: (ROOT/"deploy/tests/fixtures/group-i18n-216.go.txt").read_text(),
                  sha+":"+e.IMAGE248_SCHEMA["path"]: (ROOT/"deploy/tests/fixtures/group-image-count-248.go.txt").read_text()}
        for contract in approval["legacy_contracts"]:
            contract["checksum"] = e.checksum("旧分组明确列名读写")
            values[base+":"+contract["path"]] = "旧分组明确列名读写"
        values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version": 1, "approvals": [approval]})
        def git(*args):
            return values["diff"] if args[0] == "diff" else values[args[1]] if args[0] == "show" else ""
        return base, sha, approval, values, git

    def test_248_binds_exact_base_sql_and_schema(self):
        base, sha, approval, values, git = self.image248_fixture()
        result = e.migration_evidence(base, sha, git)
        self.assertEqual("expand", result["migration_class"])
        self.assertEqual([{"filename": e.IMAGE248_FILE, "checksum": approval["checksum"], "profile": e.IMAGE248_PROFILE}],
                         result["migration_policy"]["migrations"])
        original = values["diff"]
        for diff in (original.splitlines()[0], original.splitlines()[1], original.replace("A\t", "M\t", 1),
                     original+"\nA\tbackend/migrations/999_other.sql", original+"\nM\tbackend/ent/schema/account.go"):
            values["diff"] = diff
            with self.subTest(diff=diff), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)
        values["diff"] = original
        with self.assertRaises(RuntimeError):
            e.migration_evidence("c"*40, sha, git)

    def test_248_rejects_sql_schema_legacy_and_approval_drift(self):
        base, sha, approval, values, git = self.image248_fixture()
        for key in (sha+":"+approval["path"], base+":"+e.IMAGE248_SCHEMA["path"], sha+":"+e.IMAGE248_SCHEMA["path"],
                    *(base+":"+item["path"] for item in approval["legacy_contracts"])):
            original = values[key]
            values[key] += "\n未经审查的变化"
            with self.subTest(key=key), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)
            values[key] = original
        for entries in ([], [approval, approval], [dict(approval, legacy_contracts=[])],
                        [dict(approval, schema_change={})], [dict(approval, profile="unknown")]):
            values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version": 1, "approvals": entries})
            with self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)


    def mcp249_fixture(self):
        base, sha = e.MCP249_BASE, "b"*40
        approval = copy.deepcopy(next(item for item in json.loads((ROOT/e.APPROVALS_PATH).read_text())["approvals"]
                                      if item.get("profile") == e.MCP249_PROFILE))
        values = {"diff": "A\t"+approval["path"],
                  sha+":"+approval["path"]: (ROOT/approval["path"]).read_text()}
        for contract in approval["legacy_contracts"]:
            contract["checksum"] = e.checksum("旧用户显式列名读写与软删除")
            values[base+":"+contract["path"]] = "旧用户显式列名读写与软删除"
        values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version": 1, "approvals": [approval]})
        def git(*args):
            return values["diff"] if args[0] == "diff" else values[args[1]] if args[0] == "show" else ""
        return base, sha, approval, values, git

    def test_249_binds_exact_base_and_only_original_sql(self):
        base, sha, approval, values, git = self.mcp249_fixture()
        result = e.migration_evidence(base, sha, git)
        self.assertEqual("expand", result["migration_class"])
        self.assertTrue(result["rollback_compatible"])
        self.assertEqual([{"filename": e.MCP249_FILE, "checksum": approval["checksum"], "profile": e.MCP249_PROFILE}],
                         result["migration_policy"]["migrations"])
        original = values["diff"]
        for diff in (original.replace("A\t", "M\t"), original+"\nA\tbackend/migrations/999_other.sql",
                     original+"\nM\tbackend/ent/schema/user.go", original+"\nA\tbackend/migrations/fake_testXgo"):
            values["diff"] = diff
            with self.subTest(diff=diff), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)
        values["diff"] = original
        with self.assertRaises(RuntimeError):
            e.migration_evidence("c"*40, sha, git)
        values["diff"] += "\nA\tbackend/migrations/mcp_oauth_test.go"
        self.assertEqual(result, e.migration_evidence(base, sha, git))

    def test_249_rejects_sql_legacy_and_approval_drift(self):
        base, sha, approval, values, git = self.mcp249_fixture()
        for key in (sha+":"+approval["path"], *(base+":"+item["path"] for item in approval["legacy_contracts"])):
            original = values[key]
            values[key] += "\n未经审查的变化"
            with self.subTest(key=key), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)
            values[key] = original
        for entries in ([], [approval, approval], [dict(approval, legacy_contracts=[])],
                        [dict(approval, profile="unknown")], [dict(approval, checksum="0"*64)]):
            values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version": 1, "approvals": entries})
            with self.subTest(entries=entries), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)


    def cache250_fixture(self):
        base, sha = e.CACHE250_BASE, "b"*40
        approvals = copy.deepcopy([item for item in json.loads((ROOT/e.APPROVALS_PATH).read_text())["approvals"]
                                   if item.get("profile") == e.CACHE250_PROFILE])
        values = {"diff": "\n".join(["M\t"+e.CACHE250_SCHEMA["path"]]+["A\t"+item["path"] for item in approvals])}
        for approval in approvals:
            values[sha+":"+approval["path"]] = (ROOT/approval["path"]).read_text()
            for contract in approval["legacy_contracts"]:
                source = ((ROOT/"deploy/tests/fixtures/usage-log-before-250.go.txt").read_text()
                          if contract["path"] == e.CACHE250_SCHEMA["path"] else "旧用量明确列名读写；旧定价整体替换")
                contract["checksum"] = e.checksum(source)
                values[base+":"+contract["path"]] = source
        values[sha+":"+e.CACHE250_SCHEMA["path"]] = (ROOT/"deploy/tests/fixtures/usage-log-after-250.go.txt").read_text()
        values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version": 1, "approvals": approvals})
        def git(*args):
            return values["diff"] if args[0] == "diff" else values[args[1]] if args[0] == "show" else ""
        return base, sha, approvals, values, git

    def test_cache250_exact_scope_and_legacy_contracts(self):
        base, sha, approvals, values, git = self.cache250_fixture()
        result = e.migration_evidence(base, sha, git)
        self.assertEqual("expand", result["migration_class"])
        self.assertEqual(2, len(result["migration_policy"]["migrations"]))
        original = values["diff"]
        for diff in (original+"\nA\tbackend/migrations/999_extra.sql", original.replace("A\t", "M\t"),
                     original+"\nM\tbackend/ent/schema/user.go", original.split("\n", 1)[1]):
            values["diff"] = diff
            with self.subTest(diff=diff), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)
        values["diff"] = original
        with self.assertRaises(RuntimeError):
            e.migration_evidence("c"*40, sha, git)
        for key in (sha+":"+e.CACHE250_SCHEMA["path"], *(sha+":"+item["path"] for item in approvals),
                    *(base+":"+item["path"] for item in approvals[0]["legacy_contracts"])):
            original_value = values[key]
            values[key] += "\n未经审核的变更"
            with self.subTest(key=key), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)
            values[key] = original_value
        for entries in (approvals[:1], approvals+approvals[:1],
                        [dict(item, legacy_contracts=item["legacy_contracts"][:1]) for item in approvals],
                        [dict(item, schema_change={}) for item in approvals]):
            values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version": 1, "approvals": entries})
            with self.subTest(entries=entries), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)


    def rollup251_fixture(self):
        base, sha = e.ROLLUP251_BASE, "b"*40
        approvals = copy.deepcopy([item for item in json.loads((ROOT/e.APPROVALS_PATH).read_text())["approvals"]
                                   if item.get("profile") == e.ROLLUP251_PROFILE])
        values = {"diff": "\n".join(["M\t"+e.ROLLUP251_SCHEMA["path"]]+["A\t"+item["path"] for item in approvals])}
        for approval in approvals:
            values[sha+":"+approval["path"]] = (ROOT/approval["path"]).read_text()
            for contract in approval["legacy_contracts"]:
                source = ((ROOT/"deploy/tests/fixtures/group-image-count-248.go.txt").read_text()
                          if contract["path"] == e.ROLLUP251_SCHEMA["path"] else "旧版分组、用量及汇总明确列名读写")
                contract["checksum"] = e.checksum(source)
                values[base+":"+contract["path"]] = source
        values[sha+":"+e.ROLLUP251_SCHEMA["path"]] = (ROOT/"deploy/tests/fixtures/group-ultrafast-251.go.txt").read_text()
        values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version": 1, "approvals": approvals})
        def git(*args):
            return values["diff"] if args[0] == "diff" else values[args[1]] if args[0] == "show" else ""
        return base, sha, approvals, values, git

    def test_rollup251_fixed_scope_and_contracts(self):
        base, sha, approvals, values, git = self.rollup251_fixture()
        result = e.migration_evidence(base, sha, git)
        self.assertEqual("expand", result["migration_class"])
        self.assertEqual(3, len(result["migration_policy"]["migrations"]))
        original = values["diff"]
        for diff in (original+"\nA\tbackend/migrations/253_extra.sql", original.replace("A\t", "M\t"),
                     original+"\nM\tbackend/ent/schema/user.go", original.split("\n", 1)[1],
                     "\n".join(original.splitlines()[:-1])):
            values["diff"] = diff
            with self.subTest(diff=diff), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)
        values["diff"] = original
        with self.assertRaises(RuntimeError):
            e.migration_evidence("c"*40, sha, git)
        for key in (sha+":"+e.ROLLUP251_SCHEMA["path"], *(sha+":"+item["path"] for item in approvals),
                    *(base+":"+item["path"] for item in approvals[0]["legacy_contracts"])):
            saved = values[key]
            values[key] += "\n未经审核的变化"
            with self.subTest(key=key), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)
            values[key] = saved
        for entries in (approvals[:2], approvals+approvals[:1],
                        [dict(item, legacy_contracts=item["legacy_contracts"][:1]) for item in approvals],
                        [dict(item, schema_change={}) for item in approvals]):
            values[sha+":"+e.APPROVALS_PATH] = json.dumps({"version": 1, "approvals": entries})
            with self.subTest(entries=entries), self.assertRaises(RuntimeError):
                e.migration_evidence(base, sha, git)


if __name__ == "__main__":
    unittest.main()
