"""请求证据、智商作品和分项结论的本地回归，不调用真实渠道。"""
import json
import os
from unittest.mock import patch

from test_probe_token_audit import WorkspaceTest, KEY, mock_server, response_events, send, usage, event
from token_audit.evidence import Evidence
from token_audit.intelligence import DEFAULT_PROMPT, output_format, validate_questions
from token_audit.protocol import MessagesClient, redact
from token_audit_web.assessment import annotate
from token_audit_web.server import normalize


class EvidenceTests(WorkspaceTest):
    def test_chunk_boundaries_and_multiple_secrets(self):
        secrets = [KEY, "peer-key-with-a-different-value"]
        root = self.folder / "evidence"
        with patch.dict(os.environ, {"TOKEN_AUDIT_EVIDENCE_DIR": str(root)}):
            recorder = Evidence("http://local/v1/messages", {"text": KEY}, "session", {"x-api-key": KEY}, secrets, redact, "now")
            text = "中文开头 " + KEY + " 中间 " + secrets[1] + " 结尾"
            for byte in text.encode("utf-8"):
                recorder.feed(bytes([byte]))
            recorder.finish({"text": text})
        raw = (root / (recorder.id + ".body.txt")).read_text(encoding="utf-8")
        self.assertEqual(raw, redact(text, secrets))
        for path in root.iterdir():
            for secret in secrets:
                self.assertNotIn(secret, path.read_text(encoding="utf-8"))

    def test_error_and_partial_sse_keep_response_and_ids(self):
        for status, raw in [(400, b'{"error":{"message":"bad signature"}}'),
                            (200, event({"type": "ping"}))]:
            with self.subTest(status=status), patch.dict(os.environ, {"TOKEN_AUDIT_EVIDENCE_DIR": str(self.folder / str(status))}):
                with mock_server(lambda h, b: send(h, raw, status, headers={"x-newapi-request-id": "newapi-trace"})) as url:
                    result = MessagesClient(url, KEY).generate({"model": "m", "messages": []}, "session")
                self.assertFalse(result["success"])
                folder = self.folder / str(status)
                meta = json.loads((folder / (result["evidence_id"] + ".json")).read_text(encoding="utf-8"))
                self.assertEqual(meta["response_headers"]["x-newapi-request-id"], "newapi-trace")
                self.assertEqual(meta["request_headers"]["x-client-request-id"], result["client_request_id"])
                self.assertEqual((folder / (result["evidence_id"] + ".body.txt")).read_bytes(), raw)

    def test_cli_restores_environment_and_redacts_all_endpoint_keys(self):
        peer = "test-reference-key-never-persist"
        out = self.folder / "run"
        with patch.dict(os.environ, {"TOKEN_AUDIT_EVIDENCE_DIR": "prior", "TOKEN_AUDIT_REDACT_SECRETS": "[]"}):
            with mock_server(lambda h, b: send(h, response_events(b, usage(20000), text=peer))) as url:
                self.cli("--url", url, "--key", KEY, "--reference-url", url, "--reference-key", peer,
                         "--tests", "conversation", "--interval", "0", "--output", str(out))
            self.assertEqual(os.environ["TOKEN_AUDIT_EVIDENCE_DIR"], "prior")
            self.assertEqual(os.environ["TOKEN_AUDIT_REDACT_SECRETS"], "[]")
        for path in out.rglob("*"):
            if path.is_file():
                self.assertNotIn(peer, path.read_text(encoding="utf-8"))
                self.assertNotIn(KEY, path.read_text(encoding="utf-8"))

    def test_storage_failure_is_reported_without_sending_request(self):
        target = self.folder / "file"
        target.write_text("occupied", encoding="utf-8")
        received = []
        with patch.dict(os.environ, {"TOKEN_AUDIT_EVIDENCE_DIR": str(target)}):
            with mock_server(lambda h, b: received.append(b)) as url:
                result = MessagesClient(url, KEY).generate({"model": "m"}, "session")
        self.assertFalse(result["success"])
        self.assertEqual(received, [])
        self.assertIn("FileExistsError", result["error"])


class IntelligenceTests(WorkspaceTest):
    def test_default_and_custom_requests_keep_artifact(self):
        received = []
        svg = '<svg xmlns="http://www.w3.org/2000/svg"><text>28</text></svg>'
        def respond(handler, body):
            received.append(body)
            send(handler, response_events(body, usage(30), text=svg))
        with mock_server(respond) as url:
            code, log = self.cli("--url", url, "--key", KEY, "--tests", "intelligence", "--output", str(self.folder / "run"))
        self.assertEqual(code, 0, log)
        self.assertEqual(received[0]["messages"][0]["content"], DEFAULT_PROMPT)
        self.assertEqual(received[0]["max_tokens"], 128000)
        self.assertEqual(received[0]["output_config"], {"effort": "max"})
        plan = json.loads((self.folder / "run/plan.json").read_text(encoding="utf-8"))
        self.assertEqual(plan["intelligence"]["timeout"], 1200)
        summary = json.loads((self.folder / "run/summary.json").read_text(encoding="utf-8"))
        annotate(summary)
        self.assertEqual(summary["assessments"][0]["status"], "review")
        row = summary["rows"][0]
        self.assertEqual(row["intelligence"]["format"], "svg")
        self.assertEqual(row["result"]["text"], svg)
        evidence = json.loads((self.folder / "run/evidence" / (row["result"]["evidence_id"] + ".json")).read_text(encoding="utf-8"))
        self.assertEqual(evidence["request"], received[0])
        self.assertEqual(evidence["test"], "intelligence")

    def test_questions_text_html_and_budget_stop(self):
        received = []
        outputs = ["普通文本", "<!doctype html><html><body>HTML作品</body></html>", "<svg>未完成"]
        def respond(handler, body):
            index = len(received)
            received.append(body)
            send(handler, response_events(body, usage(30), text=outputs[index], stop="max_tokens" if index == 2 else "end_turn"))
        questions = [{"title": str(i), "prompt": "测试" + str(i)} for i in range(3)]
        with mock_server(respond) as url:
            code, log = self.cli("--url", url, "--key", KEY, "--tests", "intelligence", "--iq-effort", "none", "--iq-max-tokens", "200", "--iq-timeout", "30", "--iq-questions", json.dumps(questions), "--output", str(self.folder / "run"))
        self.assertEqual(code, 3, log)
        self.assertTrue(all("thinking" not in b and "output_config" not in b and b["max_tokens"] == 200 for b in received))
        summary = json.loads((self.folder / "run/summary.json").read_text(encoding="utf-8"))
        annotate(summary)
        self.assertEqual([r["intelligence"]["format"] for r in summary["rows"]], ["text", "html", "svg"])
        self.assertEqual(summary["assessments"][0]["status"], "unknown")

    def test_format_and_invalid_configuration(self):
        for value, kind in [('  <svg/>', "svg"), ('<!doctype html><html></html>', "html"), ('plain text', "text"), ('\x00', "text")]:
            self.assertEqual(output_format(value)[0], kind)
        for questions in ([], [{"title": "x", "prompt": ""}], [{}] * 5):
            with self.assertRaises(ValueError):
                validate_questions(questions)
        config = normalize({"url": "http://127.0.0.1", "key": KEY, "tests": ["intelligence"]}, False)
        self.assertEqual(config["iq_timeout"], 1200)
        with self.assertRaises(ValueError):
            normalize({**config, "iq_effort": "auto"}, False)

    def test_specialized_model_does_not_replace_general_model(self):
        received = []
        def respond(handler, body):
            received.append(body["model"])
            send(handler, response_events(body, usage(18049)))
        with mock_server(respond) as url:
            self.cli("--url", url, "--key", KEY, "--model", "general-model", "--tests", "conversation,fingerprint", "--test-models", '{"fingerprint":"claude-opus-5-5"}', "--interval", "0", "--output", str(self.folder / "run"))
        self.assertEqual(received, ["general-model"] * 3 + ["claude-opus-5-5"] * 3)


class AssessmentTests(WorkspaceTest):
    def test_signature_expected_rejection_and_controls(self):
        rows = []
        for item in [dict(case="seed", outcome="source_valid"),
                     dict(case="random", controls_valid=True, core=True, outcome="rejected_http_400"),
                     dict(case="random", controls_valid=True, core=True, outcome="accepted"),
                     dict(case="random", controls_valid=False, core=True, outcome="rejected_http_400"),
                     dict(case="append", controls_valid=True, outcome="rejected_http_400", reference_comparison={"status": "match"})]:
            rows.append({"test": "signature", "result": {}, "signature": item})
        summary = {"tests": ["signature"], "rows": rows}
        annotate(summary)
        self.assertEqual([r["assessment"]["status"] for r in rows], ["pass", "pass", "fail", "unknown", "pass"])
        self.assertEqual(summary["assessments"][0]["status"], "fail")

    def test_missing_round_and_missing_model_cannot_pass(self):
        row = {"test": "conversation", "result": {"success": True, "protocol_success": True}}
        summary = {"tests": ["conversation"], "rows": [row], "expected_requests": {"conversation": 3}}
        annotate(summary)
        self.assertEqual(summary["assessments"][0]["status"], "unknown")
        summary = {"tests": ["signature_freshness"], "rows": [], "signature_freshness": {"status": "unknown", "models": [{"model": "absent", "status": "skipped"}]}}
        annotate(summary)
        self.assertEqual(summary["assessments"][0]["status"], "unknown")
        self.assertIn("absent", summary["assessments"][0]["reason"])
