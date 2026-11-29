"""逐请求保存脱敏的HTTP证据，流中断时保留已接收的内容。"""
from __future__ import annotations

import codecs
import json
import os
import uuid
from pathlib import Path


class Evidence:
    def __init__(self, url, body, session, headers, secrets, redact, started_at, context=None):
        self.id = uuid.uuid4().hex
        self.redact, self.secrets = redact, [s for s in secrets if s]
        self.folder = Path(os.environ["TOKEN_AUDIT_EVIDENCE_DIR"])
        self.folder.mkdir(parents=True, exist_ok=True)
        self.data = {"id": self.id, "url": url, "method": "POST", "started_at": started_at,
                     "session_id": session, "request_headers": headers, "request": body,
                     "response_headers": {}, "state": "running", **(context or {})}
        self.decoder = codecs.getincrementaldecoder("utf-8")("replace")
        self.pending = ""
        self.keep = max([len(s) for s in self.secrets] + [1])
        self.output = (self.folder / (self.id + ".body.txt")).open("w", encoding="utf-8", newline="")
        try:
            self.save()
        except OSError:
            self.output.close()
            raise

    def save(self):
        path = self.folder / (self.id + ".json")
        temp = path.with_suffix(".pending")
        temp.write_text(json.dumps(self.redact(self.data, self.secrets), ensure_ascii=False), encoding="utf-8")
        temp.replace(path)

    def feed(self, chunk):
        self.pending = self.redact(self.pending + self.decoder.decode(chunk), self.secrets)
        end = max(0, len(self.pending) - self.keep)
        self.output.write(self.pending[:end])
        self.pending = self.pending[end:]
        self.output.flush()

    def headers(self, status, headers):
        hidden = {"set-cookie", "authorization", "proxy-authorization", "x-api-key", "api-key"}
        self.data.update(http_status=status, response_headers={k: "[已隐藏]" if k.lower() in hidden else v for k, v in headers})
        self.save()

    def close_body(self):
        if not self.output.closed:
            try:
                self.output.write(self.redact(self.pending + self.decoder.decode(b"", final=True), self.secrets))
            finally:
                self.output.close()

    def finish(self, result):
        self.close_body()
        self.data.update(state="complete", result=result)
        self.save()
