"""网页鉴权、任务生命周期和凭据隔离回归。"""
import hashlib
import http.client
import json
import os
from pathlib import Path
import secrets
import threading
import time
import unittest
from unittest.mock import patch

from test_probe_token_audit import WorkspaceTest, KEY, mock_server, response_events, send, usage
from test_probe_freshness_audit import Endpoint, endpoint_server
from token_audit.protocol import check_public_peer
from token_audit_web.server import App, Jobs, normalize, public_url, save_json


class WebTests(WorkspaceTest):
    def setUp(self):
        super().setUp()
        self.jobs = Jobs(self.folder / "runs", public_only=False)
        self.auth = {"salt": "a1" * 16, "iterations": 1000,
                     "hash": hashlib.pbkdf2_hmac("sha256", b"local-password", bytes.fromhex("a1" * 16), 1000).hex()}
        self.server = App(("127.0.0.1", 0), self.jobs, self.auth, "http://127.0.0.1")
        self.origin = "http://127.0.0.1:" + str(self.server.server_port)
        self.server.origin = self.origin
        self.thread = threading.Thread(target=self.server.serve_forever, kwargs={"poll_interval": .01}, daemon=True)
        self.thread.start()
        self.cookie = ""
        self.addCleanup(self.close)

    def close(self):
        with self.jobs.lock:
            for job_id, job in self.jobs.jobs.items():
                if job["state"] in ("queued", "running"):
                    self.jobs.cancel(job_id)
        self.jobs.queue.join()
        self.server.shutdown()
        self.server.server_close()
        self.thread.join()

    def request(self, path, data=None, origin=None, host=None, method=None):
        connection = http.client.HTTPConnection("127.0.0.1", self.server.server_port, timeout=10)
        headers = {"Host": host or self.origin.removeprefix("http://"), "Cookie": self.cookie}
        if data is not None:
            headers.update({"Content-Type": "application/json", "Origin": origin or self.origin})
        connection.request(method or ("GET" if data is None else "POST"), path, json.dumps(data) if data is not None else None, headers)
        response = connection.getresponse()
        raw = response.read()
        self.last_headers = {k.lower(): v for k, v in response.getheaders()}
        cookie = response.getheader("Set-Cookie")
        if cookie:
            self.cookie = cookie.split(";", 1)[0]
        status = response.status
        connection.close()
        try:
            return status, json.loads(raw)
        except ValueError:
            return status, raw

    def login(self):
        self.assertEqual(self.request("/api/login", {"password": "local-password"})[0], 200)

    def test_auth_origin_host_and_traversal(self):
        self.assertEqual(self.request("/api/jobs")[0], 401)
        self.assertEqual(self.request("/api/login", {"password": "wrong"})[0], 401)
        self.assertEqual(self.request("/api/login", {"password": "local-password"}, origin="https://other.example")[0], 403)
        self.assertEqual(self.request("/health", host="other.example")[0], 400)
        self.login()
        self.assertEqual(self.request("/api/me")[0], 200)
        self.assertEqual(self.request("/static/../../server.py")[0], 404)
        self.assertEqual(self.request("/api/logout", {})[0], 200)
        self.assertEqual(self.request("/api/jobs")[0], 401)

    def test_login_rate_limit(self):
        for _ in range(8):
            self.assertEqual(self.request("/api/login", {"password": "wrong"})[0], 401)
        self.assertEqual(self.request("/api/login", {"password": "local-password"})[0], 429)

    def test_models_only_needs_connection_and_does_not_generate(self):
        self.login()
        endpoint = Endpoint()
        with endpoint_server(endpoint) as url:
            status, result = self.request("/api/models", {"url": url, "key": KEY, "auth": "bearer",
                "tests": [], "model": "", "iq_questions": [{"title": "", "prompt": ""}], "iq_timeout": -1,
                "freshness_models": "invalid,,models", "peer_url": "unfinished"})
            self.assertEqual(status, 200)
            self.assertEqual(result["status"], "complete")
            self.assertEqual(result["models"], sorted(endpoint.models))
            self.assertEqual(endpoint.requests, [])
            self.assertEqual(self.jobs.jobs, {})
            self.assertNotIn(KEY, json.dumps(result))

    def test_models_auth_origin_and_invalid_connection(self):
        data = {"url": "http://127.0.0.1", "key": KEY}
        self.assertEqual(self.request("/api/models", data)[0], 401)
        self.login()
        self.assertEqual(self.request("/api/models", data, origin="https://other.example")[0], 403)
        for changes in ({"key": ""}, {"key": "bad key"}, {"url": 7}, {"auth": "invalid"}, {"url": "http://user:secret@127.0.0.1"}):
            with self.subTest(changes=changes), patch("token_audit_web.server.catalog") as catalog_mock:
                self.assertEqual(self.request("/api/models", {**data, **changes})[0], 400)
                catalog_mock.assert_not_called()

    def test_models_partial_directory_and_key_redaction(self):
        self.login()
        partial = {"status": "unknown", "models": ["model-a"], "reason": "upstream " + KEY}
        with patch("token_audit_web.server.catalog", return_value=partial):
            status, data = self.request("/api/models", {"url": "http://127.0.0.1", "key": KEY})
        self.assertEqual(status, 200)
        self.assertEqual(data["status"], "unknown")
        self.assertEqual(data["models"], ["model-a"])
        self.assertNotIn(KEY, json.dumps(data))

    def test_job_generation_download_and_secret_redaction(self):
        self.login()
        endpoint = Endpoint()
        with endpoint_server(endpoint) as url:
            config = {"url": url, "key": KEY, "tests": ["signature_freshness"], "freshness_models": "claude-opus-5-5",
                      "freshness_interval": 1, "require_awsb": True, "label": "本地测试"}
            status, plan = self.request("/api/plan", config)
            self.assertEqual(status, 200)
            self.assertEqual(plan["target_requests_max"], 2)
            self.assertEqual(endpoint.requests, [])
            status, job = self.request("/api/jobs", config)
            self.assertEqual(status, 201)
            self.assertNotIn(KEY, json.dumps(job))
            self.jobs.queue.join()
        status, detail = self.request("/api/jobs/" + job["id"])
        self.assertEqual(status, 200)
        self.assertEqual(detail["state"], "finished")
        self.assertEqual(detail["summary"]["signature_freshness"]["status"], "pass")
        self.assertEqual(detail["completed_requests"], 2)
        sample = detail["summary"]["rows"][0]["freshness"]["signatures"][0]
        self.assertIsInstance(sample["sent_at"], float)
        self.assertIsInstance(sample["received_at"], float)
        self.assertIsInstance(sample["f2_f1_f21"], int)
        self.assertLessEqual(int(sample["sent_at"]), sample["f2_f1_f21"])
        self.assertLessEqual(sample["f2_f1_f21"], int(sample["received_at"]))
        self.assertNotIn("request", detail["summary"]["rows"][0])
        self.assertEqual(self.request("/api/jobs/" + job["id"] + "/files/report.md")[0], 200)
        for path in self.folder.rglob("*"):
            if path.is_file():
                self.assertNotIn(KEY.encode(), path.read_bytes())
        self.assertEqual(self.request("/api/jobs/" + job["id"] + "/delete", {})[0], 200)
        self.assertFalse((self.jobs.root / job["id"]).exists())

    def test_evidence_preview_auth_and_legacy(self):
        self.login()
        svg = '<svg xmlns="http://www.w3.org/2000/svg"><script>parent.compromised=true</script><text>作品</text></svg>'
        with mock_server(lambda h, b: send(h, response_events(b, usage(50), text=svg))) as url:
            status, job = self.request("/api/jobs", {"url": url, "key": KEY, "tests": ["intelligence"]})
            self.assertEqual(status, 201)
            self.jobs.queue.join()
        _, detail = self.request("/api/jobs/" + job["id"])
        self.assertEqual(detail["summary"]["assessments"][0]["status"], "review")
        ref = detail["summary"]["rows"][0]["request_ref"]
        path = "/api/jobs/" + job["id"]
        _, evidence = self.request(path + "/evidence/" + ref)
        self.assertEqual(evidence["request"]["max_tokens"], 128000)
        self.assertIn("message_stop", evidence["response_body"])
        self.assertEqual(evidence["result"]["ids"]["x-oneapi-request-id"], "test-upstream-id")
        self.assertNotIn(KEY, json.dumps(evidence))
        self.assertEqual(self.request(path + "/evidence")[1]["items"][0]["id"], ref)
        status, preview = self.request(path + "/preview/" + ref)
        self.assertEqual(status, 200)
        self.assertIn("作品", preview.decode("utf-8"))
        self.assertIn("sandbox;", self.last_headers["content-security-policy"])
        self.assertIn("script-src 'none'", self.last_headers["content-security-policy"])
        self.assertIn("connect-src 'none'", self.last_headers["content-security-policy"])
        status, head = self.request(path + "/preview/" + ref, method="HEAD")
        self.assertEqual(status, 200)
        self.assertEqual(head, b"")
        self.assertEqual(int(self.last_headers["content-length"]), len(preview))
        self.assertIn("sandbox;", self.last_headers["content-security-policy"])
        self.assertEqual(self.request(path + "/preview/" + "f" * 32, method="HEAD")[0], 400)
        self.assertIn(url, self.request("/api/jobs")[1]["jobs"][0]["config"]["url"])
        summary_path = self.jobs.root / job["id"] / "result/summary.json"
        summary = json.loads(summary_path.read_text(encoding="utf-8"))
        summary["rows"][0]["result"].pop("evidence_id")
        summary["rows"][0]["endpoint_role"] = "B"
        summary["signature_relay"] = {"peer_url": "https://peer.example/v1/messages"}
        save_json(summary_path, summary)
        self.assertEqual(self.request(path)[1]["summary"]["rows"][0]["request_ref"], "legacy-0")
        legacy = self.request(path + "/evidence/legacy-0")[1]
        self.assertTrue(legacy["legacy"])
        self.assertEqual(legacy["url"], "https://peer.example/v1/messages")
        self.request("/api/logout", {})
        self.assertEqual(self.request(path + "/preview/" + ref)[0], 401)
        self.assertEqual(self.request(path + "/preview/" + ref, method="HEAD")[0], 401)
        self.assertEqual(self.request(path + "/evidence/" + ref)[0], 401)

    def test_custom_questions_and_scoped_model_budget(self):
        self.login()
        config = {"url": "http://127.0.0.1", "key": KEY, "model": "generic-model",
                  "tests": ["intelligence", "fingerprint"], "test_models": {"fingerprint": "claude-opus-5-5"},
                  "iq_questions": [{"title": "长题目", "prompt": "题" * 12000}], "iq_effort": "high", "iq_max_tokens": 4096, "iq_timeout": 1500}
        status, plan = self.request("/api/plan", config)
        self.assertEqual(status, 200)
        self.assertEqual(plan["target_requests_max"], 4)
        self.assertEqual(plan["intelligence"], {"questions": 1, "effort": "high", "max_tokens": 4096, "timeout": 1500})
        self.assertEqual(plan["test_models"], {"fingerprint": "claude-opus-5-5"})

    def test_queued_and_running_cancellation(self):
        self.login()
        with endpoint_server(Endpoint()) as url:
            config = normalize({"url": url, "key": KEY, "tests": ["signature_freshness"], "freshness_models": "claude-opus-5-5", "freshness_interval": 20}, False)
            first = self.jobs.add(config)
            deadline = time.monotonic() + 5
            while self.jobs.jobs[first["id"]]["state"] == "queued" and time.monotonic() < deadline:
                time.sleep(.02)
            second = self.jobs.add(config)
            self.jobs.cancel(second["id"])
            self.jobs.cancel(first["id"])
            self.jobs.queue.join()
        self.assertEqual(self.jobs.jobs[first["id"]]["state"], "cancelled")
        self.assertEqual(self.jobs.jobs[second["id"]]["state"], "cancelled")
        self.assertEqual(self.jobs.pending, {})

    def test_restart_marks_unfinished_without_replay(self):
        job_id = secrets.token_hex(12)
        root = self.folder / "restore"
        (root / job_id).mkdir(parents=True)
        save_json(root / job_id / "job.json", {"id": job_id, "state": "running"})
        restarted = Jobs(root, False)
        self.assertEqual(restarted.jobs[job_id]["state"], "interrupted")
        self.assertEqual(restarted.pending, {})

    def test_private_addresses_and_actual_peer_are_rejected(self):
        for url in ("http://127.0.0.1", "http://169.254.169.254", "http://[::1]"):
            with self.assertRaises(ValueError):
                public_url(url)
        class Socket:
            def getpeername(self):
                return ("127.0.0.1", 80)
        class Connection:
            sock = Socket()
        with patch.dict(os.environ, {"TOKEN_AUDIT_PUBLIC_ONLY": "1"}), self.assertRaises(ValueError):
            check_public_peer(Connection())


if __name__ == "__main__":
    unittest.main()
