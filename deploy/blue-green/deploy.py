#!/usr/bin/env python3
"""双槽发布执行器。默认观察一小时；显式强制策略允许超时退役并记录中断风险。"""
import argparse
import copy
import fcntl
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import time
import threading
import uuid

SLOTS = {"blue": 18080, "green": 18082}
LEGACY_SHA = "cfd9afa871def9ebd457bb95fb4c2e8b4b02b34f"
LEGACY_OWNER = "legacy-v0.1.234"
LEGACY_DEFAULT_TTL = 3600
LEGACY_ACCESS_LOG = Path("/var/log/nginx/sub2api-legacy.access.log")
NGINX_ROOT = Path("/etc/nginx")
VHOSTS = {"api": ("api.saviour.cc.cd", 2503), "direct": ("direct.saviour.cc.cd", 443)}
FORCED_STOP_GRACE = 60
INFLIGHT_V1 = "billing_inflight_aggregate_v1"


def probe_tls(host):
    # 回环访问绕过 CDN，显式信任 Nginx 已配置的 Origin 证书；仍校验域名、有效期及证书。
    origin = ["--cacert", "/root/cert/saviour.cc.cd/saviour.cc.cd.pem"] if host == VHOSTS["api"][0] else []
    return ["--noproxy", "*", *origin]


class Refused(RuntimeError):
    pass


def require(condition, message):
    if not condition:
        raise Refused(message)


def atomic_write(path, content):
    path = Path(path)
    temporary = path.with_name(path.name + ".next")
    with temporary.open("w", encoding="utf-8") as stream:
        os.chmod(temporary, 0o600)
        stream.write(content)
        stream.flush()
        os.fsync(stream.fileno())
    os.replace(temporary, path)
    fd = os.open(path.parent, os.O_RDONLY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def bytes_value(value):
    match = re.fullmatch(r"([0-9]+)(KiB|MiB|GiB|B)?", str(value))
    require(match is not None, "GOMEMLIMIT 必须是显式字节数，不接受 off 或比例预算")
    return int(match[1]) * {None: 1, "B": 1, "KiB": 1024, "MiB": 1024**2, "GiB": 1024**3}[match[2]]


def require_matching_runtime(slot, expected, actual_entries):
    actual = dict(item.split("=", 1) for item in actual_entries if "=" in item)
    for name in ("DATABASE_MAX_OPEN_CONNS", "GOMEMLIMIT", "JWT_SECRET", "TOTP_ENCRYPTION_KEY"):
        require(actual.get(name) == expected.get(name), f"{slot} 的实际运行参数 {name} 与批准清单不一致；不按新清单推算旧实例资源")


def same_release(left, right):
    # 重跑时 CI run/attempt 可能变化；镜像、提交、迁移基线和预留协议必须一致。
    return all(left.get(key) == right.get(key) for key in
               ("sha","image","compatible_from","migration_class","rollback_compatible","migration_policy","inflight_protocol"))


def inflight_protocol(release):
    proof = release.get("inflight_protocol")
    if proof is not None:
        require(proof == {"name": INFLIGHT_V1, "base": release["compatible_from"],
                          "sha": release["sha"], "image": release["image"]}, "预留协议证据与发布清单不符")
    return proof


def resource_check(sample, config):
    free = sample["maximum"] - sample["reserved"] - sample["used"]
    db_min = int(config.get("database_free_min",32))
    mem_min = int(config.get("memory_free_min_bytes",1024**3))
    require(db_min > 0 and mem_min > 0, "实际余量阈值必须为正，不关闭资源保护")
    require(free >= db_min, f"数据库实际可用连接 {free} 低于发布余量 {db_min}，保留当前流量")
    require(sample["memory_available"] >= mem_min, "实际可用内存不足，保留当前流量")


def update_legacy_gate(previous, sample, quiet_seconds, now):
    report = dict(previous or {})
    identity_keys = ("legacy_container_id","switched_at","active_slot","active_instance_id")
    if any(report.get(key) != sample.get(key) for key in identity_keys):
        report = {}
    previous_marker = report.get("access_log_marker")
    same_marker = previous_marker is None or previous_marker == sample["access_log_marker"]
    clear = not sample["blockers"] and same_marker
    first_clear = report.get("first_clear_at") if clear else None
    if clear and first_clear is None:
        first_clear = now
    report.update(sample)
    report["first_clear_at"] = first_clear
    report["quiet_seconds"] = quiet_seconds
    report["quiet_elapsed"] = max(0, now-first_clear) if first_clear is not None else 0
    report["eligible"] = clear and report["quiet_elapsed"] >= quiet_seconds
    report["observed_at"] = now
    return report


class Deployment:
    def __init__(self, directory):
        self.directory = Path(directory).resolve()
        self.root = self.directory / "blue-green"
        self.state_path = self.root / "state.json"
        self.config = None
        self.force_after_window = False
        if self.state_path.is_file():
            self.config = json.loads((self.root / "config.json").read_text())
            self.state = json.loads(self.state_path.read_text())
        else:
            self.state = self.legacy_baseline()
        require(self.state.get("schema") == 1 and self.state.get("active") in SLOTS, "部署状态格式无效")

    def machine_id(self):
        return Path("/etc/machine-id").read_text().strip()

    def container_name(self, slot):
        return "sub2api" if self.state["slots"].get(slot, {}).get("legacy") else "sub2api-"+slot

    def legacy_baseline(self):
        require(str(self.directory) == "/root/proj/sub2api/deploy", "首次初始化只允许固定生产目录")
        require(not self.inspect("sub2api-blue") and not self.inspect("sub2api-green"), "状态缺失但槽位容器已存在，拒绝猜测活动实例")
        old = self.inspect("sub2api")
        require(old and old["State"]["Running"], "找不到运行中的旧单实例")
        require(old["Config"].get("Labels", {}).get("org.opencontainers.image.revision") == LEGACY_SHA, "未知旧版不能自动套用 v0.1.234 迁移路径")
        require(old["NetworkSettings"]["Ports"].get("8080/tcp") == [{"HostIp":"127.0.0.1", "HostPort":"18080"}], "旧应用端口不匹配")
        self.mount("sub2api", self.directory/"data", "/app/data")
        return {"schema":1, "generation":0, "active":"blue", "phase":"stable", "slots":{"blue":{
            "legacy":True, "sha":LEGACY_SHA, "version":"0.1.234", "image":old["Image"],
            "container_id":old["Id"], "instance_id":"legacy-v0.1.234"}}}

    def initialize(self, release):
        # 只在固定 SHA 门禁和精确无迁移变化证据已完成后写入首次部署状态。
        require(release.get("compatible_from") == LEGACY_SHA and release.get("migration_class") == "none", "首次迁移必须无数据库变化")
        require(release.get("ci_sha") == release.get("sha") and release.get("ci") == "success" and release.get("security") == "success", "首次迁移门禁未通过")
        require(re.fullmatch(r"[a-f0-9]{40}", release.get("sha", "")) and re.fullmatch(r"[A-Za-z0-9._/:-]+@sha256:[a-f0-9]{64}", release.get("image", "")), "首次迁移缺少固定版本")
        source = self.directory/"docker-compose.yml"
        require(source.read_bytes() == (self.directory/"docker-compose.sub2api.yml").read_bytes(), "活动 Compose 不一致")
        full = self.run("nginx", "-T").stdout
        require("worker_shutdown_timeout" not in full, "Nginx 不得强制终止旧 worker")
        require("/etc/nginx/conf.d/*.conf" in full, "Nginx 未加载 conf.d")
        for host,port in VHOSTS.values():
            self.run("curl", "--fail", "--silent", "--max-time", "5", "--resolve", f"{host}:{port}:127.0.0.1", *probe_tls(host), f"https://{host}:{port}/health")
        journal = self.root/"bootstrap.json"
        if journal.exists():
            saved = json.loads(journal.read_text())
            require(saved["state"] == self.state, "初始化期间旧容器身份发生变化")
            self.config = saved["config"]
        else:
            vhosts = {kind:str(((NGINX_ROOT/"sites-enabled")/("sub2api-"+host)).resolve()) for kind,(host,_) in VHOSTS.items()}
            originals = {}
            for kind, path in vhosts.items():
                text = Path(path).read_text()
                host, port = VHOSTS[kind]
                require(Path(path).is_relative_to(NGINX_ROOT) and "server_name "+host+";" in text and re.search(r"listen\s+"+str(port)+r"\s+ssl", text), "代理入口不匹配")
                require(text.count("proxy_pass http://127.0.0.1:18080;") == 1 and "proxy_pass http://sub2api_active;" not in text, "不能自动改写未知代理配置")
                originals[path] = text
            self.config = {"machine_id":self.machine_id(), "compose_sha256":hashlib.sha256(source.read_bytes()).hexdigest(),
                "vhosts":vhosts, "original_vhosts":originals, "upstream_file":str(NGINX_ROOT/"conf.d/sub2api-blue-green.conf"),
                "probes":[{"url":f"https://{host}:{port}/readyz", "resolve":f"{host}:{port}:127.0.0.1"} for host,port in VHOSTS.values()],
                "database_free_min":32, "memory_free_min_bytes":1024**3}
            require(not Path(self.config["upstream_file"]).exists(), "蓝绿代理文件已存在但状态缺失，拒绝覆盖")
            atomic_write(journal, json.dumps({"state":self.state,"config":self.config}, ensure_ascii=False, indent=2))
        require(self.config["compose_sha256"] == hashlib.sha256(source.read_bytes()).hexdigest(), "初始化期间 Compose 已变更")
        (self.root/"run").mkdir(exist_ok=True, mode=0o700)
        os.chown(self.root/"run",1000,1000)
        os.chmod(self.root/"run",0o700)
        # 先将两入口转换成共用 upstream，但仍指向旧应用；reload 不终止现存连接。
        for path, original in self.config["original_vhosts"].items():
            transformed = self.transform_vhost(original)
            require(Path(path).read_text() in (original, transformed), "初始化期间代理配置被其他操作修改")
            atomic_write(path, transformed)
        atomic_write(self.config["upstream_file"], self.proxy_config("blue"))
        try:
            self.run("nginx", "-t")
            self.run("nginx", "-s", "reload")
        except Exception:
            for path,original in self.config["original_vhosts"].items():
                atomic_write(path, original)
            Path(self.config["upstream_file"]).unlink(missing_ok=True)
            self.run("nginx", "-t")
            self.run("nginx", "-s", "reload")
            raise
        atomic_write(self.root/"config.json", json.dumps(self.config, ensure_ascii=False, indent=2))
        self.save(bootstrap_completed_at=time.time())

    def transform_vhost(self, original):
        return original.replace("proxy_pass http://127.0.0.1:18080;", "proxy_pass http://sub2api_active;\n        add_header X-Sub2api-Slot $sub2api_slot always;")

    def proxy_config(self, slot, include_legacy=None):
        text = "# API/direct 共用，由蓝绿发布器管理\nupstream sub2api_active { server 127.0.0.1:%d; }\n" % SLOTS[slot]
        text += "map $upstream_addr $sub2api_slot { default unknown; 127.0.0.1:18080 blue; 127.0.0.1:18082 green; }\n"
        if include_legacy is None:
            include_legacy = any(s.get("legacy") for s in self.state["slots"].values())
        if include_legacy:
            # 固定 Unix 私有通道，仅应用 uid 可穿过 0700 父目录；旧实例仍自行鉴权和计费。
            text += ("server { listen unix:%s; server_name legacy; access_log %s combined; client_max_body_size 256m; client_header_buffer_size 16k; large_client_header_buffers 8 32k; location / {\n"
                     "proxy_pass http://127.0.0.1:18080; proxy_http_version 1.1;\n"
                     "proxy_set_header Host $http_host; proxy_set_header X-Real-IP $http_x_real_ip;\n"
                     "proxy_set_header X-Forwarded-For $http_x_forwarded_for; proxy_set_header X-Forwarded-Proto https;\n"
                     "proxy_set_header Upgrade $http_upgrade; proxy_set_header Connection $connection_upgrade;\n"
                     "proxy_request_buffering off; proxy_buffering off; proxy_next_upstream off;\n"
                     "proxy_read_timeout 3600s; proxy_send_timeout 3600s; } }\n") % (self.root/"run/legacy.sock", LEGACY_ACCESS_LOG)
        return text

    def resources(self):
        sql = "SELECT json_build_object('maximum',current_setting('max_connections')::int,'reserved',current_setting('superuser_reserved_connections')::int+coalesce(current_setting('reserved_connections',true),'0')::int,'used',(SELECT count(*) FROM pg_stat_activity WHERE backend_type='client backend'))"
        result = self.run("docker", "exec", "sub2api-postgres", "sh", "-c", 'exec psql -U "${POSTGRES_USER:-postgres}" -d "${POSTGRES_DB:-sub2api}" -Atc "$1"', "psql", sql)
        connections = json.loads(result.stdout)
        meminfo = {line.split(':')[0]:int(line.split()[1])*1024 for line in Path("/proc/meminfo").read_text().splitlines()}
        sample = {**connections, "memory_available":meminfo["MemAvailable"], "memory_total":meminfo["MemTotal"]}
        resource_check(sample, self.config)
        self.save(resources=sample)
        return sample

    def pricing_guard(self, release):
        return any(entry.get("profile") == "reasoning-empty-239-v1"
                   for entry in release.get("migration_policy", {}).get("migrations", []))

    def pricing_guard_sql(self, mode):
        spec = importlib.util.spec_from_file_location("pricing_guard", Path(__file__).with_name("pricing-guard.py"))
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        return module.check_sql() if mode == "check" else module.release_sql()

    def pricing_guard_database(self, mode):
        sql = self.pricing_guard_sql(mode)
        if mode == "check":
            sql = "BEGIN READ ONLY; SET LOCAL statement_timeout='5s'; " + sql + "; COMMIT;"
        result = self.run("docker", "exec", "sub2api-postgres", "sh", "-c",
                          'exec psql -X -qAt -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-postgres}" -d "${POSTGRES_DB:-sub2api}" -c "$1"', "guard", sql)
        return json.loads(result.stdout) if mode == "check" else None

    def verify_pricing_guard(self, release):
        if self.pricing_guard(release):
            report = self.pricing_guard_database("check")
            require(report.get("valid") is True and report.get("migrations") is True, "239计费保护或迁移账本不完整，禁止切流或回滚")

    def finish_pricing_guard(self):
        release = self.state.get("release", {})
        if not self.pricing_guard(release) or self.state.get("rollback"):
            return
        self.finish_migration_guard(release, self.pricing_guard_database, "pricing_guard_result")

    def platform_guard(self, release):
        return any(entry.get("profile") == "platform-guarded-241-v1"
                   for entry in release.get("migration_policy", {}).get("migrations", []))

    def platform_guard_database(self, mode):
        spec = importlib.util.spec_from_file_location("platform_guard", Path(__file__).with_name("platform-guard.py"))
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        sql = module.release_sql() if mode == "release" else "BEGIN READ ONLY; SET LOCAL statement_timeout='5s'; " + module.check_sql() + "; COMMIT;"
        result = self.run("docker", "exec", "sub2api-postgres", "sh", "-c",
                          'exec psql -X -qAt -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-postgres}" -d "${POSTGRES_DB:-sub2api}" -c "$1"', "guard", sql)
        return json.loads(result.stdout) if mode == "check" else None

    def verify_migration_guards(self, release):
        self.verify_pricing_guard(release)
        if self.reseller255_guard(release):
            report = self.reseller255_guard_database("check")
            require(all(report.get(key) is True for key in ("valid", "migrations", "schema")), "255代理计价保护、结构或账本不完整，禁止切流或回滚")
        if self.reseller254_guard(release):
            report = self.reseller254_guard_database("check")
            require(all(report.get(key) is True for key in ("valid", "migrations", "schema")), "254代理保护、结构或账本不完整，禁止切流或回滚")
        if self.monitor243_guard(release):
            report = self.monitor243_guard_database("check")
            require(all(report.get(key) is True for key in ("valid", "migrations", "schema")), "243监控保护、结构或账本不完整，禁止切流或回滚")
        if self.ultrafast252_guard(release):
            report = self.ultrafast252_guard_database("check")
            require(all(report.get(key) is True for key in ("valid", "migrations", "schema")), "252渠道Ultrafast保护、结构或账本不完整，禁止切流或回滚")
        if self.cache250_guard(release):
            report = self.cache250_guard_database("check")
            require(report.get("valid") is True and report.get("migrations") is True, "249/250定价保护或账本不完整，禁止切流或回滚")
        if self.platform_guard(release):
            report = self.platform_guard_database("check")
            require(all(report.get(key) is True for key in ("valid", "migrations", "schema")), "241平台保护或迁移账本不完整，禁止切流或回滚")
        if self.platform242_guard(release):
            report = self.platform242_guard_database("check")
            require(all(report.get(key) is True for key in ("valid", "migrations", "schema")), "242平台保护或迁移账本不完整，禁止切流或回滚")

    def platform242_guard(self, release):
        return any(entry.get("profile") == "platform-guarded-242-v1"
                   for entry in release.get("migration_policy", {}).get("migrations", []))

    def platform242_guard_database(self, mode):
        spec = importlib.util.spec_from_file_location("platform242_guard", Path(__file__).with_name("platform242-guard.py"))
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        sql = module.release_sql() if mode == "release" else "BEGIN READ ONLY; SET LOCAL statement_timeout='5s'; " + module.check_sql() + "; COMMIT;"
        result = self.run("docker", "exec", "sub2api-postgres", "sh", "-c",
                          'exec psql -X -qAt -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-postgres}" -d "${POSTGRES_DB:-sub2api}" -c "$1"', "guard", sql)
        return json.loads(result.stdout) if mode == "check" else None

    def monitor243_guard(self, release):
        return any(entry.get("profile") == "monitor-provider-guarded-243-v1"
                   for entry in release.get("migration_policy", {}).get("migrations", []))

    def monitor243_guard_database(self, mode):
        spec = importlib.util.spec_from_file_location("monitor243_guard", Path(__file__).with_name("monitor243-guard.py"))
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        sql = module.release_sql() if mode == "release" else "BEGIN READ ONLY; SET LOCAL statement_timeout='5s'; " + module.check_sql() + "; COMMIT;"
        result = self.run("docker", "exec", "sub2api-postgres", "sh", "-c",
                          'exec psql -X -qAt -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-postgres}" -d "${POSTGRES_DB:-sub2api}" -c "$1"', "guard", sql)
        return json.loads(result.stdout) if mode == "check" else None

    def reseller255_guard(self, release):
        return any(entry.get("profile") == "reseller-pricing-guarded-255-v1"
                   for entry in release.get("migration_policy", {}).get("migrations", []))

    def reseller255_guard_database(self, mode):
        spec = importlib.util.spec_from_file_location("reseller255_guard", Path(__file__).with_name("reseller255-guard.py"))
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        sql = module.release_sql() if mode == "release" else "BEGIN READ ONLY; SET LOCAL statement_timeout='5s'; " + module.check_sql() + "; COMMIT;"
        result = self.run("docker", "exec", "sub2api-postgres", "sh", "-c",
                          'exec psql -X -qAt -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-postgres}" -d "${POSTGRES_DB:-sub2api}" -c "$1"', "guard", sql)
        return json.loads(result.stdout) if mode == "check" else None

    def reseller254_guard(self, release):
        return any(entry.get("profile") == "reseller-guarded-254-v1"
                   for entry in release.get("migration_policy", {}).get("migrations", []))

    def reseller254_guard_database(self, mode):
        # 重叠期新旧实例的扣费能力不同，空档案约束必须持续到旧实例完全退役。
        check = """SELECT json_build_object(
          'valid', EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid='public.reseller_profiles'::regclass
              AND conname='sub2api_bg254_hold' AND contype='c' AND convalidated AND conenforced
              AND pg_get_expr(conbin,conrelid)='false'),
          'migrations', EXISTS(SELECT 1 FROM public.schema_migrations WHERE filename='254_resellers.sql'
              AND checksum='b3c10907295b0ada3442622ebde05abaf76e3ffcabd1f13e5a7b0c124b3ec4e5'),
          'schema', NOT EXISTS(SELECT 1 FROM public.reseller_profiles)
              AND NOT EXISTS(SELECT 1 FROM public.reseller_bindings)
              AND NOT EXISTS(SELECT 1 FROM public.users WHERE role='reseller')
              AND EXISTS(SELECT 1 FROM pg_trigger WHERE tgrelid='public.users'::regclass
                  AND tgname='reseller_role' AND tgenabled='O' AND tgfoid='public.reseller_role_guard()'::regprocedure)
        )"""
        if mode == "check":
            sql = "BEGIN READ ONLY; SET LOCAL statement_timeout='5s'; " + check + "; COMMIT;"
        else:
            require(mode == "release", "未知的代理保护操作")
            sql = """BEGIN;
              SET LOCAL lock_timeout='1s';
              SET LOCAL statement_timeout='5s';
              SET LOCAL transaction_timeout='10s';
              LOCK TABLE ONLY public.reseller_profiles IN ACCESS EXCLUSIVE MODE NOWAIT;
              DO $guard$
              DECLARE report json;
              BEGIN
                report := (""" + check + """);
                IF report->>'migrations' IS DISTINCT FROM 'true' THEN
                  RAISE EXCEPTION '代理迁移账本不符';
                END IF;
                IF EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid='public.reseller_profiles'::regclass
                    AND conname='sub2api_bg254_hold') THEN
                  IF report->>'valid' IS DISTINCT FROM 'true' OR report->>'schema' IS DISTINCT FROM 'true' THEN
                    RAISE EXCEPTION '代理保护或基线不符';
                  END IF;
                  ALTER TABLE public.reseller_profiles DROP CONSTRAINT sub2api_bg254_hold;
                END IF;
              END $guard$; COMMIT;"""
        result = self.run("docker", "exec", "sub2api-postgres", "sh", "-c",
                          'exec psql -X -qAt -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-postgres}" -d "${POSTGRES_DB:-sub2api}" -c "$1"', "guard", sql)
        return json.loads(result.stdout) if mode == "check" else None

    def finish_migration_guards(self):
        self.finish_pricing_guard()
        release = self.state.get("release", {})
        if self.reseller255_guard(release) and not self.state.get("rollback"):
            self.finish_migration_guard(release, self.reseller255_guard_database, "reseller255_guard_result")
        if self.reseller254_guard(release) and not self.state.get("rollback"):
            self.finish_migration_guard(release, self.reseller254_guard_database, "reseller254_guard_result")
        if self.monitor243_guard(release) and not self.state.get("rollback"):
            self.finish_migration_guard(release, self.monitor243_guard_database, "monitor243_guard_result")
        if self.ultrafast252_guard(release) and not self.state.get("rollback"):
            self.finish_migration_guard(release, self.ultrafast252_guard_database, "ultrafast252_guard_result")
        if self.cache250_guard(release) and not self.state.get("rollback"):
            self.finish_migration_guard(release, self.cache250_guard_database, "cache250_guard_result")
        if self.platform_guard(release) and not self.state.get("rollback"):
            self.finish_migration_guard(release, self.platform_guard_database, "platform_guard_result")
        if self.platform242_guard(release) and not self.state.get("rollback"):
            self.finish_migration_guard(release, self.platform242_guard_database, "platform242_guard_result")
        self.finish_inflight_accounting()

    def ultrafast252_guard(self, release):
        return any(entry.get("profile") == "channel-ultrafast-guarded-252-v1"
                   for entry in release.get("migration_policy", {}).get("migrations", []))

    def ultrafast252_guard_database(self, mode):
        spec = importlib.util.spec_from_file_location("ultrafast252_guard", Path(__file__).with_name("ultrafast252-guard.py"))
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        sql = module.release_sql() if mode == "release" else "BEGIN READ ONLY; SET LOCAL statement_timeout='5s'; " + module.check_sql() + "; COMMIT;"
        result = self.run("docker", "exec", "sub2api-postgres", "sh", "-c",
                          'exec psql -X -qAt -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-postgres}" -d "${POSTGRES_DB:-sub2api}" -c "$1"', "guard", sql)
        return json.loads(result.stdout) if mode == "check" else None

    def cache250_guard(self, release):
        return any(entry.get("profile") == "openai-cache-249-250-v1"
                   for entry in release.get("migration_policy", {}).get("migrations", []))

    def cache250_guard_database(self, mode):
        spec = importlib.util.spec_from_file_location("cache250_guard", Path(__file__).with_name("cache250-guard.py"))
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        sql = module.release_sql() if mode == "release" else "BEGIN READ ONLY; SET LOCAL statement_timeout='5s'; " + module.check_sql() + "; COMMIT;"
        result = self.run("docker", "exec", "sub2api-postgres", "sh", "-c",
                          'exec psql -X -qAt -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-postgres}" -d "${POSTGRES_DB:-sub2api}" -c "$1"', "guard", sql)
        return json.loads(result.stdout) if mode == "check" else None

    def set_inflight_mode(self, mode, owner="", *, preserve=False):
        require(mode in ("compat", "aggregate"), "非法预留统计模式")
        previous = self.state.get("inflight_accounting", {})
        expected = ""
        if preserve:
            expected = self.state["slots"][self.state["active"]]["instance_id"]
            require(mode == previous.get("mode") == "aggregate" and previous.get("generation")
                    and previous.get("owner") == expected, "累计统计基线不匹配")
        generation = previous["generation"] if preserve else uuid.uuid4().hex
        script = """
local key=KEYS[1]
local generation=ARGV[3]
local current=redis.call('HMGET',key,'mode','owner','generation')
if ARGV[4]~='' then
 if current[1]~='aggregate' or current[3]~=generation or (current[2]~=ARGV[4] and current[2]~=ARGV[2]) then
  return '{}'
 end
elseif current[1]==ARGV[1] and current[2]==ARGV[2] and current[3] and current[3]~='' then
 generation=current[3]
end
redis.call('HSET',key,'mode',ARGV[1],'owner',ARGV[2],'generation',generation)
return cjson.encode({mode=redis.call('HGET',key,'mode'),owner=redis.call('HGET',key,'owner'),generation=redis.call('HGET',key,'generation')})
"""
        result = self.run("docker", "exec", "sub2api-redis", "redis-cli", "--raw", "EVAL", script,
                          "1", "billing:inflight:accounting", mode, owner, generation, expected)
        confirmed = json.loads(result.stdout)
        require(confirmed.get("mode") == mode and confirmed.get("owner") == owner and confirmed.get("generation")
                and (not preserve or confirmed["generation"] == generation),
                "无法确认预留统计切换，停止发布或回滚")
        # 保代次交接与 active 一次落盘。若中断，允许按相同目标和代次重试。
        if not preserve:
            self.save(inflight_accounting=confirmed)
        return confirmed

    def prepare_inflight(self, target, *, starting=False, rollback=False):
        """启动前检查已有写入者，激活前复核双槽。只有同协议连续累计时允许换归属。"""
        release = self.state.get("release", {})
        slots = self.state["slots"]
        active = self.state["active"]
        proof = inflight_protocol(release)
        if (not proof or self.state.get("inflight_accounting", {}).get("mode") != "aggregate"
                or slots[active].get("legacy") or INFLIGHT_V1 not in slots[active].get("capabilities", [])):
            self.set_inflight_mode("compat")
            return False
        base, candidate = (target, active) if rollback else (active, target)
        require(slots[base]["sha"] == proof["base"] and not self.inspect("sub2api"),
                "预留协议活动基线不符或仍有历史实例")
        if not starting:
            require(slots[candidate]["sha"] == proof["sha"] and slots[candidate]["image"] == proof["image"],
                    "预留协议候选身份不符")
        for slot in ([active] if starting else [active, target]):
            info = slots[slot]
            container = self.inspect("sub2api-" + slot)
            require(container and container["Id"] == info["container_id"] and container["State"]["Running"]
                    and container["Config"]["Image"] == info["image"]
                    and container["Config"].get("Labels", {}).get("org.opencontainers.image.revision") == info["sha"],
                    "预留统计容器身份不匹配")
            env = dict(item.split("=", 1) for item in container["Config"]["Env"] if "=" in item)
            self.check_inflight_redis(env)
            snapshot = self.control(slot)
            require(snapshot["instance_id"] == info["instance_id"] and not snapshot.get("sealed")
                    and (slot != active or (snapshot["state"] == "active" and snapshot.get("ready"))),
                    "预留统计实例身份或状态不匹配")
            if INFLIGHT_V1 not in snapshot.get("capabilities", []) or INFLIGHT_V1 not in info.get("capabilities", []):
                self.set_inflight_mode("compat")
                raise Refused("预留统计能力与证据不符，已转兼容模式，停止切流")
            self.control(slot, "check")
        owner = slots[active]["instance_id"]
        if not starting and self.state["phase"] in ("switching", "rolling_back"):
            # 仅已切到目标的双入口允许恢复一次中断的归属交接。
            if self.probe(slots[target]["instance_id"]):
                owner = slots[target]["instance_id"]
        self.set_inflight_mode("aggregate", owner, preserve=True)
        return True

    @staticmethod
    def check_inflight_redis(env):
        # 发布器通过 sub2api-redis 的 redis-cli 操作默认逻辑库。
        require(env.get("REDIS_HOST") == "redis" and str(env.get("REDIS_PORT")) == "6379"
                and str(env.get("REDIS_DB")) == "0", "预留统计 Redis 地址或逻辑库不匹配")

    def finish_inflight_accounting(self):
        active = self.state.get("active")
        serving = self.state.get("slots", {}).get(active, {})
        if INFLIGHT_V1 not in serving.get("capabilities", []):
            return
        require(self.state["phase"] == "stable" and not self.state.get("pending") and set(self.state["slots"]) == {active},
                "旧实例尚未退出，禁止启用累计统计")
        for slot in SLOTS:
            container = self.inspect("sub2api-" + slot)
            if slot == active:
                require(container and container["Id"] == serving["container_id"] and container["State"]["Running"], "累计统计活动容器身份不匹配")
            else:
                require(container is None, "旧容器仍存在，禁止启用累计统计")
        require(self.inspect("sub2api") is None, "历史旧实例仍存在，禁止启用累计统计")
        snapshot = self.control(active)
        require(snapshot["instance_id"] == serving["instance_id"] and snapshot.get("ready") and
                INFLIGHT_V1 in snapshot.get("capabilities", []), "无法确认活动实例支持累计统计")
        self.control(active, "check")
        shared = self.state.get("inflight_accounting", {}).get("mode") == "aggregate"
        self.set_inflight_mode("aggregate", serving["instance_id"], preserve=shared)

    def finish_migration_guard(self, release, database, result_key):
        # 旧槽仍存在或身份、配置、健康异常时，必须保留新旧版本的写入兼容保护。
        require(self.state["phase"] == "stable" and not self.state.get("pending"), "旧实例尚未退役，保留迁移兼容保护")
        active = self.state["active"]
        serving = self.state["slots"][active]
        require(set(self.state["slots"]) == {active} and serving["sha"] == release["sha"], "活动提交不匹配，保留迁移兼容保护")
        require(self.machine_id() == self.config["machine_id"], "解除迁移兼容保护的目标机器不匹配")
        source = self.directory / "docker-compose.yml"
        require(source.read_bytes() == (self.directory / "docker-compose.sub2api.yml").read_bytes()
                and hashlib.sha256(source.read_bytes()).hexdigest() == self.config["compose_sha256"], "生产Compose变化，保留迁移兼容保护")
        for slot in SLOTS:
            container = self.inspect("sub2api-" + slot)
            if slot == active:
                require(container and container["Id"] == serving["container_id"] and container["State"]["Running"], "活动容器身份不匹配")
            else:
                require(container is None, "旧容器仍存在，保留迁移兼容保护")
        require(self.inspect("sub2api") is None, "存在历史旧应用，保留迁移兼容保护")
        self.mount("sub2api-postgres", self.directory / "postgres_data", "/var/lib/postgresql/data")
        self.mount("sub2api-" + active, self.directory / "data", "/app/data")
        require(self.candidate_probe(active, serving["instance_id"]) and self.probe(serving["instance_id"]), "活动双入口不健康，保留迁移兼容保护")
        database("release")
        self.save(**{result_key: {"release_sha": release["sha"], "status": "released", "released_at": time.time()}})

    def run(self, *args, check=True):
        result = subprocess.run(args, cwd=self.directory, text=True, capture_output=True, check=False)
        if check and result.returncode:
            # 命令可能包含环境密钥，不将完整 argv/stdout 写入日志。
            raise Refused(f"{args[0]} 操作失败，退出码 {result.returncode}: {result.stderr[-1200:]}")
        return result

    def save(self, **changes):
        self.state.update(changes)
        self.state["updated_at"] = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
        atomic_write(self.state_path, json.dumps(self.state, ensure_ascii=False, indent=2) + "\n")

    def control(self, slot, action="state"):
        info = self.state["slots"].get(slot, {})
        if info.get("legacy"):
            require(action in ("state", "check"), "旧版没有管理操作，禁止假造排空或退役")
            live = self.inspect("sub2api")
            require(live and live["Id"] == info["container_id"] and live["State"]["Running"], "旧版容器身份/状态变化")
            self.run("curl", "--fail", "--silent", "--max-time", "5", "http://127.0.0.1:18080/health")
            return {"instance_id":info["instance_id"], "state":"active", "legacy":True, "sealed":False}
        command = ["curl", "--fail", "--silent", "--show-error", "--max-time", "5", "--unix-socket", str(self.root / "run" / (slot + ".sock"))]
        if action in ("activate", "drain", "retire"):
            command += ["-X", "POST"]
        output = self.run(*command, "http://localhost/" + action).stdout
        return json.loads(output) if action == "state" else output

    def inspect(self, container):
        result = self.run("docker", "inspect", container, check=False)
        return json.loads(result.stdout)[0] if result.returncode == 0 else None

    def mount(self, container, source, destination):
        data = self.inspect(container)
        require(data is not None, f"缺少现有容器 {container}")
        actual = [m for m in data["Mounts"] if m["Destination"] == destination]
        require(len(actual) == 1 and actual[0]["Type"] == "bind" and actual[0]["Source"] == str(source), f"{container} 数据挂载不匹配")

    def preflight(self, release, needs_capacity=True):
        require(re.fullmatch(r"[a-f0-9]{40}", release["sha"]), "发布 SHA 无效")
        validate_release_checks(release)
        active = self.state["slots"][self.state["active"]]
        require(release.get("compatible_from") == active["sha"], "未提供针对当前活动提交的迁移兼容审查")
        require(release.get("migration_class") in ("none", "expand"), "破坏性或未知迁移禁止普通蓝绿发布")
        policy = release.get("migration_policy")
        require(isinstance(policy, dict) and policy.get("version") == 1 and isinstance(policy.get("migrations"), list), "缺少候选启动迁移保护清单")
        require(bool(policy["migrations"]) == (release["migration_class"] == "expand"), "迁移类型与启动保护清单不符")
        require(self.machine_id() == self.config["machine_id"], "目标机器指纹不匹配")
        source = self.directory / "docker-compose.yml"
        require(source.read_bytes() == (self.directory / "docker-compose.sub2api.yml").read_bytes(), "活动 Compose 与二开清单不一致")
        require(hashlib.sha256(source.read_bytes()).hexdigest() == self.config["compose_sha256"], "Compose 变更未经首次迁移配置审查")
        self.mount("sub2api-postgres", self.directory / "postgres_data", "/var/lib/postgresql/data")
        self.mount("sub2api-redis", self.directory / "redis_data", "/data")
        for slot in self.state["slots"]:
            self.mount(self.container_name(slot), self.directory / "data", "/app/data")
        # 两个入口必须引用同一个 upstream，切流只有一个原子替换点。
        require(set(self.config["vhosts"]) == {"api", "direct"}, "必须核验 API 与 direct 两个入口")
        for path in self.config["vhosts"].values():
            contents = Path(path).read_text()
            require("proxy_pass http://sub2api_active;" in contents, "入口尚未迁移到统一 upstream")
        full_nginx = self.run("nginx", "-T").stdout
        require("worker_shutdown_timeout" not in full_nginx, "不能配置强制终止旧 Nginx worker 的超时")
        compose = json.loads(self.run("docker", "compose", "-f", str(source), "config", "--format", "json").stdout)
        service = compose["services"]["sub2api"]
        env = service["environment"]
        require(len(env.get("JWT_SECRET", "")) >= 32 and re.fullmatch(r"[a-fA-F0-9]{64}",env.get("TOTP_ENCRYPTION_KEY", "")), "蓝绿必须显式配置共享 JWT/TOTP 密钥；不自动改写生产参数")
        for slot in self.state["slots"]:
            running = self.inspect(self.container_name(slot))
            require_matching_runtime(slot, env, running["Config"]["Env"])
        # 上限不等于预留：保持现有服务上限，仅对实际占用和发布余量做硬检查。
        sample = self.resources()
        if 2*int(env["DATABASE_MAX_OPEN_CONNS"]) > sample["maximum"] or 2*bytes_value(env["GOMEMLIMIT"]) > sample["memory_total"]:
            print("::warning::双实例配置上限超配；按实际资源余量发布，不降低正常服务上限", file=sys.stderr)
        return compose

    def render(self, slot, release, compose):
        spec = copy.deepcopy(compose["services"]["sub2api"])
        spec.pop("depends_on", None)
        spec["image"] = release["image"]
        spec["container_name"] = "sub2api-" + slot
        spec["restart"] = "on-failure"
        if release["migration_class"] == "expand":
            spec["restart"] = "no"
        spec["ports"] = [{"target": 8080, "published": str(SLOTS[slot]), "host_ip": "127.0.0.1", "protocol": "tcp"}]
        spec["environment"].update({"LIFECYCLE_MODE": "standby", "LIFECYCLE_SOCKET": "/run/sub2api/"+slot+".sock", "LOG_OUTPUT_FILE_PATH": "/app/instance-logs/sub2api.log", "LIFECYCLE_LEGACY": str(any(s.get("legacy") for s in self.state["slots"].values())).lower()})
        spec["environment"]["SUB2API_BLUE_GREEN_MIGRATIONS"] = json.dumps(release["migration_policy"], separators=(",", ":"))
        for name in ("run", "logs/"+slot):
            path = self.root/name
            path.mkdir(parents=True, exist_ok=True, mode=0o700)
            # 项目 Dockerfile 固定使用 uid/gid 1000；只管理新槽的私有目录。
            os.chown(path,1000,1000)
            os.chmod(path,0o700)
        spec.setdefault("volumes", []).extend([
            {"type": "bind", "source": str(self.root/"run"), "target": "/run/sub2api"},
            {"type": "bind", "source": str(self.root/"logs"/slot), "target": "/app/instance-logs"},
        ])
        networks = {key: {"external": True, "name": value["name"]} for key,value in compose["networks"].items()}
        path = self.root / (slot + ".json")
        atomic_write(path, json.dumps({"services": {slot: spec}, "networks": networks}, indent=2))
        return path

    def probe(self, expected):
        for probe in self.config["probes"]:
            result = self.run("curl", "--fail", "--silent", "--show-error", "--max-time", "5", "--http1.1", "-H", "Connection: close", "--resolve", probe["resolve"], *probe_tls(probe["resolve"].split(":",1)[0]), "-D", "-", (probe["url"].replace("/readyz", "/health") if expected == "legacy-v0.1.234" else probe["url"]), check=False)
            header = "x-sub2api-slot: blue" if expected == "legacy-v0.1.234" else "x-sub2api-instance: " + expected
            if result.returncode != 0 or header.lower() not in result.stdout.lower():
                return False
        return len(self.config["probes"]) == 2

    def candidate_probe(self, slot, expected):
        # Unix 管理接口健康不代表 Docker 端口映射可达；切流前验证实际接入端口。
        result = self.run("curl", "--fail", "--silent", "--show-error", "--max-time", "3", "-D", "-", "http://127.0.0.1:%d/readyz" % SLOTS[slot], check=False)
        return result.returncode == 0 and ("x-sub2api-instance: "+expected).lower() in result.stdout.lower()

    def nginx_workers(self):
        # PID 与启动 tick 一同记录，避免重跑时误把 PID 复用当作旧 worker。
        # 只观察执行器所在 PID 命名空间，不能把 Docker 中无关站点的 Nginx
        # 误记为本次 reload 的旧 worker；读取自身命名空间失败时仍拒绝继续。
        proc = Path("/proc")
        namespace = (proc / "self/ns/pid").readlink()
        result = {}
        for entry in proc.iterdir():
            if entry.name.isdigit():
                try:
                    if (b"nginx: worker process" in (entry / "cmdline").read_bytes()
                            and (entry / "ns/pid").readlink() == namespace):
                        result[entry.name] = (entry / "stat").read_text().rsplit(")", 1)[1].split()[19]
                except (FileNotFoundError, ProcessLookupError):
                    pass
        return result

    def old_workers_present(self):
        current = self.nginx_workers()
        return any(current.get(pid) == tick for pid,tick in self.state.get("old_workers",{}).items())

    def legacy_environment_ttl(self):
        values = [LEGACY_DEFAULT_TTL, 3600]
        for name in ("sub2api", self.container_name(self.state["active"])):
            data = self.inspect(name)
            if not data:
                continue
            env = dict(item.split("=",1) for item in data["Config"].get("Env",[]) if "=" in item)
            for key in ("GATEWAY_OPENAI_WS_STICKY_SESSION_TTL_SECONDS", "GATEWAY_OPENAI_WS_STICKY_RESPONSE_ID_TTL_SECONDS"):
                value = env.get(key, "")
                if value.isdigit() and int(value) > 0:
                    values.append(int(value))
        return max(values)

    def legacy_affinity(self):
        script = """local cursor='0'; local count=0; local minttl=-1; local maxttl=-1; repeat local result=redis.call('SCAN',cursor,'MATCH',ARGV[1],'COUNT',1000); cursor=result[1]; for _,key in ipairs(result[2]) do if redis.call('GET',key)==ARGV[2] then local ttl=redis.call('PTTL',key); count=count+1; if minttl<0 or ttl<minttl then minttl=ttl end; if ttl>maxttl then maxttl=ttl end end end until cursor=='0'; return {count,minttl,maxttl}"""
        result = self.run("docker","exec","sub2api-redis","redis-cli","--raw","EVAL",script,"0","lifecycle:affinity:*",LEGACY_OWNER)
        values = [line for line in result.stdout.splitlines() if re.fullmatch(r"-?[0-9]+",line)]
        require(len(values) == 3, "无法统计旧版会话归属，禁止退役")
        return {"count":int(values[0]), "min_ttl_ms":int(values[1]), "max_ttl_ms":int(values[2])}

    def legacy_access_marker(self):
        try:
            stat = LEGACY_ACCESS_LOG.stat()
            return [stat.st_dev,stat.st_ino,stat.st_size,stat.st_mtime_ns]
        except FileNotFoundError:
            return [0,0,0,0]

    def legacy_connection_counts(self):
        tcp = self.run("ss","-Htan","state","established","( sport = :18080 or dport = :18080 )")
        unix = self.run("ss","-Hxa","state","connected")
        return {"tcp_18080":len(tcp.stdout.splitlines()), "legacy_unix":sum(str(self.root/"run/legacy.sock") in line for line in unix.stdout.splitlines())}

    def legacy_external_connections(self):
        old = self.inspect("sub2api")
        if not old or not old["State"].get("Running"):
            return 0
        result = self.run("nsenter","-t",str(old["State"]["Pid"]),"-n","ss","-Htan","state","established",check=False)
        if result.returncode:
            return None
        count = 0
        for line in result.stdout.splitlines():
            columns = line.split()
            if len(columns) < 4:
                continue
            def port(value):
                try:
                    return int(value.rsplit(":",1)[1])
                except ValueError:
                    return -1
            local_port, peer_port = port(columns[2]), port(columns[3])
            if local_port != 8080 and peer_port not in (5432,6379):
                count += 1
        return count

    def ensure_legacy_observer(self):
        old = self.state.get("pending")
        require(old and self.state["slots"][old].get("legacy"), "当前没有待退役旧版")
        with LEGACY_ACCESS_LOG.open("a"):
            pass
        proxy = Path(self.config["upstream_file"])
        previous = proxy.read_text()
        expected = self.proxy_config(self.state["active"], include_legacy=True)
        if previous != expected:
            atomic_write(proxy, expected)
        try:
            self.run("nginx","-t")
            self.run("nginx","-s","reload")
            require(self.probe(self.state["slots"][self.state["active"]]["instance_id"]), "增加旧版专属观测日志后双入口验证失败")
        except Exception:
            atomic_write(proxy,previous)
            self.run("nginx","-t")
            self.run("nginx","-s","reload")
            raise

    def legacy_gate_sample(self):
        old = self.state.get("pending")
        require(old and self.state["slots"][old].get("legacy"), "当前没有待退役旧版")
        info = self.state["slots"][old]
        container = self.inspect("sub2api")
        require(container and container["Id"] == info["container_id"] and container["State"]["Running"], "旧版容器身份或状态变化")
        now = time.time()
        minimum_age = self.legacy_environment_ttl()
        age = now-float(self.state.get("switched_at",0))
        current_workers = self.nginx_workers()
        old_workers = sum(current_workers.get(pid) == tick for pid,tick in self.state.get("old_workers",{}).items())
        connections = self.legacy_connection_counts()
        affinity = self.legacy_affinity()
        blockers = []
        if age < minimum_age:
            blockers.append("sticky_ttl_not_elapsed")
        if old_workers:
            blockers.append("pre_switch_nginx_workers")
        if connections["tcp_18080"]:
            blockers.append("legacy_tcp_connections")
        if connections["legacy_unix"]:
            blockers.append("legacy_unix_connections")
        if affinity["count"]:
            blockers.append("legacy_affinity")
        return {"schema":1,"legacy_container_id":info["container_id"],"switched_at":self.state.get("switched_at"),
                "active_slot":self.state["active"],"active_instance_id":self.state["slots"][self.state["active"]]["instance_id"],
                "minimum_age_seconds":minimum_age,"age_seconds":age,"old_workers_present":old_workers,
                **connections,"legacy_affinity":affinity,"old_external_connections":self.legacy_external_connections(),
                "access_log_marker":self.legacy_access_marker(),"blockers":blockers}

    def wait_legacy_retire_gate(self, window, quiet_seconds):
        require(window >= 0 and quiet_seconds >= 0, "旧版退役观察参数不能为负数")
        self.ensure_legacy_observer()
        path = self.root/"legacy-retire.json"
        previous = json.loads(path.read_text()) if path.is_file() else {}
        sample = self.legacy_gate_sample()
        identity_keys = ("legacy_container_id","switched_at","active_slot","active_instance_id")
        if previous and any(previous.get(key) != sample[key] for key in identity_keys):
            previous = {}
        deadline = time.monotonic()+window
        while True:
            report = update_legacy_gate(previous,sample,quiet_seconds,time.time())
            atomic_write(path,json.dumps(report,ensure_ascii=False,indent=2)+"\n")
            if report["eligible"]:
                return report
            if time.monotonic() >= deadline:
                reasons = report["blockers"] or ["quiet_window"]
                raise Refused("旧版退役门禁未通过："+",".join(reasons))
            previous = report
            time.sleep(min(5,max(0.1,deadline-time.monotonic())))
            sample = self.legacy_gate_sample()

    def pull_release_image(self, release):
        if release.get("validation_mode", "ci") != "local":
            self.run("docker","pull",release["image"])
        self.verify_release_image(release)

    def verify_release_image(self, release):
        image = json.loads(self.run("docker","image","inspect",release["image"]).stdout)[0]
        if release.get("validation_mode") == "local":
            require(image.get("Id") == release["image"], "本地镜像ID与验收镜像不一致")
        require(image["Config"].get("Labels",{}).get("org.opencontainers.image.revision") == release["sha"], "镜像 revision 与已验收提交不一致")

    def retire_legacy_for_release(self, release):
        old = self.state.get("pending")
        require(old and self.state["slots"][old].get("legacy"), "没有可执行的一次性旧版退役")
        operation = self.state.get("legacy_retire_operation")
        if operation:
            require(same_release(operation["release"],release), "另一个旧版退役发布尚未恢复")
            report = operation["gate"]
        else:
            report = json.loads((self.root/"legacy-retire.json").read_text())
            require(report.get("eligible") is True, "旧版退役门禁没有形成可复核凭据")
            fresh = self.legacy_gate_sample()
            identity_keys = ("legacy_container_id","switched_at","active_slot","active_instance_id")
            require(not fresh["blockers"] and fresh["access_log_marker"] == report.get("access_log_marker")
                    and all(fresh[key] == report.get(key) for key in identity_keys), "旧版退役凭据形成后实例身份或客户活动发生变化")
            self.verify_release_image(release)
            operation = {"release":release,"legacy_container_id":self.state["slots"][old]["container_id"],
                         "active_slot":self.state["active"],"active_instance_id":self.state["slots"][self.state["active"]]["instance_id"],
                         "image_prepared":True,"gate":report}
            self.save(phase="legacy_retiring",legacy_retire_operation=operation)
        require(report.get("eligible") is True, "旧版退役门禁没有形成可复核凭据")
        require(operation.get("image_prepared") is True, "候选镜像尚未准备，禁止退役旧版")
        require(operation.get("legacy_container_id") == self.state["slots"][old]["container_id"], "旧版容器身份变化")
        require(operation.get("active_slot") == self.state["active"]
                and operation.get("active_instance_id") == self.state["slots"][self.state["active"]]["instance_id"], "活动实例身份变化")
        self.verify_release_image(release)
        active = self.state["active"]
        proxy = Path(self.config["upstream_file"])
        expected = self.proxy_config(active,include_legacy=False)
        if proxy.read_text() != expected:
            atomic_write(proxy,expected)
        self.run("nginx","-t")
        self.run("nginx","-s","reload")
        require(self.probe(self.state["slots"][active]["instance_id"]), "封闭旧版入口后活动实例验证失败")
        deadline = time.monotonic()+30
        while str(self.root/"run/legacy.sock") in self.run("ss","-Hxl").stdout:
            require(time.monotonic() < deadline, "旧版 Unix 入口仍在监听，保留旧容器")
            time.sleep(0.1)
        self.save(legacy_sealed_at=time.time())
        connections = self.legacy_connection_counts()
        require(not connections["tcp_18080"] and not connections["legacy_unix"], "封闭旧版入口后仍有连接，保留旧容器")
        container = self.inspect("sub2api")
        stop_started = self.state.get("legacy_stop_started_at")
        if container and container["State"]["Running"]:
            require(container["Id"] == operation["legacy_container_id"], "旧版容器身份改变，拒绝停止")
            stop_started = time.strftime("%Y-%m-%dT%H:%M:%SZ",time.gmtime())
            self.save(legacy_stop_started_at=stop_started)
            self.run("docker","stop","-t","-1","sub2api")
            container = self.inspect("sub2api")
        result = self.state.get("legacy_retire_result")
        if container:
            require(container["Id"] == operation["legacy_container_id"] and not container["State"]["Running"], "旧版容器未正常停止")
            require(container["State"].get("ExitCode") == 0, "旧版容器退出码非零，不删除退役凭据")
            logged = self.run("docker","logs","--since",stop_started,"sub2api",check=False) if stop_started else None
            logs = (logged.stdout+logged.stderr) if logged else ""
            logs_verified = logged is not None and logged.returncode == 0
            usage_drop_count = logs.count("usage_record.task_dropped")
            forced_shutdown_count = logs.count("Server forced to shutdown")
            result = {"release_sha":release["sha"],"exit_code":container["State"].get("ExitCode"),"usage_drop_count":usage_drop_count,
                      "forced_shutdown_count":forced_shutdown_count,"logs_verified":logs_verified,
                      "clean":logs_verified and usage_drop_count == 0 and forced_shutdown_count == 0,
                      "completed_at":time.time()}
            self.save(legacy_retire_result=result)
            self.run("docker","rm","sub2api")
        require(result is not None, "旧版已移除但退役结果缺失，拒绝猜测")
        (self.root/"run/legacy.sock").unlink(missing_ok=True)
        slots = dict(self.state["slots"]); del slots[old]
        self.save(slots=slots,pending=None,phase="stable",pending_reason=None,legacy_retained=False,
                  old_workers={},legacy_retired_at=time.time(),legacy_retire_operation=None,
                  prepared_release=release,last_error=None)
        return result

    def switch(self, slot):
        shared = self.prepare_inflight(slot)
        instance = self.control(slot)
        expected = self.state["slots"][slot]["instance_id"]
        require(instance["instance_id"] == expected and instance["state"] in ("standby", "active"), "候选实例身份/状态发生变化")
        self.resources()
        self.control(slot, "activate")
        require(self.candidate_probe(slot, expected), "候选实际接入端口未就绪，保持原有流量")
        proxy = Path(self.config["upstream_file"])
        if self.state["phase"] != "switching":
            self.save(phase="switching", previous_proxy=proxy.read_text(), old_workers=self.nginx_workers())
        switch_started = time.monotonic()
        if not self.probe(expected):
            atomic_write(proxy, self.proxy_config(slot))
            try:
                workers = dict(self.state.get("old_workers",{})); workers.update(self.nginx_workers())
                self.save(old_workers=workers)
                self.run("nginx", "-t")
                self.run("nginx", "-s", "reload")
                deadline = time.monotonic()+10
                while not self.probe(expected):
                    require(time.monotonic() < deadline, "切流尚未确认；保留两实例，禁止排空或销毁")
                    time.sleep(0.1)
            except Exception:
                # 不盲目销毁候选；配置回退失败同样保留状态供重跑处理。
                previous = self.control(self.state["active"])
                require(previous["state"] == "active", "旧实例不再可激活；保留两实例，不盲目回切")
                self.control(self.state["active"],"check")
                atomic_write(proxy, self.state["previous_proxy"])
                self.run("nginx", "-t")
                self.run("nginx", "-s", "reload")
                raise
        old = self.state["active"]
        accounting = self.set_inflight_mode("aggregate", expected, preserve=True) if shared else self.state["inflight_accounting"]
        self.save(active=slot, pending=old, phase="switched", switched_at=time.time(), drain_started_at=time.time(), switch_seconds=time.monotonic()-switch_started, verified_instance=expected,
                  inflight_accounting=accounting, last_error=None)

    def rollback(self, window=3600):
        self.verify_migration_guards(self.state.get("release", {}))
        # 只能回到尚未封闭接入的保留实例；不是重新创建旧镜像。
        if self.state.get("rollback"):
            operation = self.state["rollback"]
            if self.state["phase"] != "rolling_back":
                self.drain(window)
                return
        else:
            target = self.state.get("pending")
            require(target and self.state["phase"] in ("switched", "draining", "drain_pending"), "没有可安全回滚的保留实例")
            release = self.state.get("release", {})
            require(release.get("rollback_compatible") is True and release.get("compatible_from") == self.state["slots"][target]["sha"], "缺少精确版本的数据库回滚兼容审查")
            operation = {"from": self.state["active"], "to": target}
        target = operation["to"]
        previous = operation["from"]
        require(target == self.state.get("pending") and previous == self.state["active"], "回滚目标与原发布不一致")
        shared = self.prepare_inflight(target, rollback=True)
        if not self.state.get("rollback"):
            self.save(rollback=operation, phase="rolling_back", old_workers=self.nginx_workers())
        expected = self.state["slots"][target]["instance_id"]
        instance = self.control(target)
        require(instance["instance_id"] == expected and not instance.get("sealed") and instance["state"] in ("active", "draining", "drained"), "旧实例不可恢复；保留当前流量")
        container = self.inspect(self.container_name(target))
        require(container and container["Id"] == self.state["slots"][target]["container_id"], "回滚容器身份不匹配")
        self.control(target, "check")
        if not self.state["slots"][target].get("legacy"):
            self.control(target, "activate")
            require(self.candidate_probe(target, expected), "旧实例实际接入端口不可用，保持当前流量")
        if not self.probe(expected):
            proxy = Path(self.config["upstream_file"])
            atomic_write(proxy, self.proxy_config(target))
            workers = dict(self.state.get("old_workers", {})); workers.update(self.nginx_workers())
            self.save(old_workers=workers)
            self.run("nginx", "-t")
            self.run("nginx", "-s", "reload")
            deadline = time.monotonic()+10
            while not self.probe(expected):
                require(time.monotonic() < deadline, "回滚切流未确认，保留两个实例")
                time.sleep(0.1)
        accounting = self.set_inflight_mode("aggregate", expected, preserve=True) if shared else self.state["inflight_accounting"]
        self.save(active=target, pending=previous, phase="draining", rollback_at=time.time(), drain_started_at=time.time(), verified_instance=expected,
                  inflight_accounting=accounting, last_error=None)
        self.drain(window)

    def clear_retired_affinity(self, instance_id):
        script = "local result=redis.call('SCAN',ARGV[1],'MATCH','lifecycle:affinity:*','COUNT',1000); local removed=0; for _,key in ipairs(result[2]) do if redis.call('GET',key)==ARGV[2] then removed=removed+redis.call('DEL',key) end end; return {result[1],removed}"
        checkpoint = self.state.get("forced_retire_result",{})
        require(checkpoint.get("instance_id") == instance_id, "归属清理缺少对应实例的关停凭据")
        cursor, removed = checkpoint.get("affinity_cursor","0"), 0
        deadline = time.monotonic()+60
        while True:
            output = self.run("docker","exec","sub2api-redis","redis-cli","--raw","EVAL",script,"0",cursor,instance_id).stdout.splitlines()
            require(len(output) == 2 and all(value.isdigit() for value in output), "旧实例归属清理失败，保留待退役状态")
            cursor = output[0]
            removed += int(output[1])
            if cursor == "0":
                break
            if time.monotonic() >= deadline:
                self.save(forced_retire_result=dict(checkpoint,affinity_cursor=cursor,affinity_removed=checkpoint.get("affinity_removed",0)+removed))
                raise Refused("旧实例归属清理超时，已保存游标，可重跑继续处理")
            time.sleep(0.005)
        output = self.run("docker","exec","sub2api-redis","redis-cli","--raw","DEL","lifecycle:live:"+instance_id).stdout.strip()
        require(output in ("0", "1"), "旧实例存活租约清理失败")
        return removed

    def force_retire_pending(self):
        old, active = self.state.get("pending"), self.state["active"]
        require(old in SLOTS and old != active, "强制退役必须指向非活动旧槽")
        require(self.state["phase"] in ("switched","draining","drain_pending","force_retiring"), "当前发布阶段不允许强制退役")
        previous, serving = self.state["slots"][old], self.state["slots"][active]
        require(not previous.get("legacy"), "无生命周期的首次旧版仍须使用独立 legacy 门禁")
        require(self.machine_id() == self.config["machine_id"], "强制退役目标机器不匹配")
        instance = self.control(active)
        require(instance["instance_id"] == serving["instance_id"] and instance["state"] == "active"
                and not instance.get("sealed"), "活动实例身份或状态不匹配，禁止强制退役")
        self.control(active,"check")
        container = self.inspect("sub2api-"+active)
        require(container and container["Id"] == serving["container_id"], "活动容器身份不匹配")
        require(self.candidate_probe(active,serving["instance_id"]) and self.probe(serving["instance_id"]), "活动双入口未就绪，禁止强制退役")
        container = self.inspect("sub2api-"+old)
        operation = self.state.get("forced_retire_operation")
        if operation is None:
            require(container and container["Id"] == previous["container_id"], "旧容器身份不匹配")
            self.mount("sub2api-"+old,self.directory/"data","/app/data")
            try:
                snapshot = self.control(old)
            except Refused:
                snapshot = {"state":"unavailable","work_unknown":True}
            else:
                require(snapshot["instance_id"] == previous["instance_id"] and snapshot["state"] in ("draining", "drained"), "旧实例未进入排空，禁止强制退役")
            operation = {"slot":old,"instance_id":previous["instance_id"],"container_id":previous["container_id"],
                         "active":active,"active_instance_id":serving["instance_id"],"active_container_id":serving["container_id"],
                         "release_sha":getattr(self,"execution_release_sha",None) or self.state.get("release",{}).get("sha"),"started_at":time.time(),"before":snapshot,
                         "reason":"drain_deadline_exceeded","stop_grace_seconds":FORCED_STOP_GRACE}
            self.save(phase="force_retiring",forced_retire_operation=operation)
        require(operation["slot"] == old and operation["instance_id"] == previous["instance_id"]
                and operation["container_id"] == previous["container_id"] and operation["active"] == active
                and operation["active_instance_id"] == serving["instance_id"] and operation["active_container_id"] == serving["container_id"], "强制退役恢复身份发生变化")
        result = self.state.get("forced_retire_result")
        if container is not None:
            require(container["Id"] == operation["container_id"], "旧容器已被替换，禁止停止")
            if container["State"]["Running"]:
                if "stop_started_at" not in operation:
                    operation = dict(operation,stop_started_at=time.time())
                    self.save(forced_retire_operation=operation)
                remaining = max(0,FORCED_STOP_GRACE-int(time.time()-operation["stop_started_at"]))
                self.run("docker","stop","-t",str(remaining),operation["container_id"])
                container = self.inspect("sub2api-"+old)
            require(container and container["Id"] == operation["container_id"] and not container["State"]["Running"], "旧实例尚未停止，不能清理归属")
            since = time.strftime("%Y-%m-%dT%H:%M:%SZ",time.gmtime(operation["started_at"]))
            logged = self.run("docker","logs","--since",since,operation["container_id"],check=False)
            logs = logged.stdout+logged.stderr
            if not (result and result.get("instance_id") == previous["instance_id"] and result.get("started_at") == operation["started_at"] and "stopped_at" in result):
                result = dict(operation,exit_code=container["State"].get("ExitCode"),oom_killed=container["State"].get("OOMKilled",False),
                              logs_verified=logged.returncode == 0,usage_drop_count=logs.count("usage_record.task_dropped"),
                              forced_shutdown_count=logs.count("Server forced to shutdown"),forced=True,stopped_at=time.time())
                result["clean_exit"] = result["exit_code"] == 0 and result["logs_verified"] and result["usage_drop_count"] == 0 and result["forced_shutdown_count"] == 0
                result["usage_loss_unknown"] = not result["clean_exit"]
                self.save(forced_retire_result=result)
        else:
            require(result and result.get("instance_id") == previous["instance_id"] and "stopped_at" in result, "旧容器缺失且无强制关停取证记录")
        removed = self.clear_retired_affinity(previous["instance_id"])
        result = dict(result,affinity_removed=result.get("affinity_removed",0)+removed,affinity_cursor="0")
        self.save(forced_retire_result=result)
        require(not self.old_workers_present(), "旧实例已停止，但旧代理 worker 尚未退出；禁止复用槽位，不强杀其他站点连接")
        require(self.probe(serving["instance_id"]), "旧实例停止后活动入口检查失败，保留退役状态")
        container = self.inspect("sub2api-"+old)
        if container is not None:
            require(container["Id"] == operation["container_id"] and not container["State"]["Running"], "旧容器状态改变，拒绝删除")
            self.run("docker","rm",operation["container_id"])
        socket = self.root/"run"/(old+".sock")
        if socket.is_socket():
            socket.unlink()
        require(not socket.exists(), "旧socket路径类型异常，拒绝复用")
        slots = dict(self.state["slots"])
        del slots[old]
        result = dict(result,completed_at=time.time())
        self.save(slots=slots,pending=None,phase="stable",forced_retire_result=result,forced_retire_operation=None,
                  pending_reason=None,retired_at=time.time(),prepared_release=None,last_error=None)
        self.finish_inflight_accounting()
        print("::warning::旧实例已按超时强制策略回收；可能中断旧请求，不代表无损退役或用量完整",file=sys.stderr)

    def finish_retirement(self, old, expected):
        receipt_path = self.root/"run"/(old+".sock.retired")
        require(receipt_path.is_file(), "退役凭据缺失；不推断旧实例已排空")
        receipt = json.loads(receipt_path.read_text())
        require(receipt.get("instance_id") == expected and receipt.get("sealed") is True, "退役凭据与旧实例不匹配")
        container = self.inspect("sub2api-"+old)
        if container is not None:
            require(container["Id"] == self.state["slots"][old]["container_id"], "容器身份改变，拒绝停止")
            # 正常退役退出码为零，on-failure 不会重启它。
            self.run("docker", "stop", "-t", "-1", "sub2api-"+old)
            self.run("docker", "rm", "sub2api-"+old)
        slots = dict(self.state["slots"]); del slots[old]
        self.save(slots=slots, pending=None, phase="stable", drained_at=time.time(), prepared_release=None, last_error=None)
        self.finish_inflight_accounting()

    def drain(self, window):
        old = self.state.get("pending")
        if not old:
            return True
        if self.state["phase"] == "force_retiring":
            self.force_retire_pending()
            return True
        if self.state["slots"][old].get("legacy"):
            self.control(old, "check")
            self.save(phase="drain_pending", pending_reason="legacy_unverifiable", legacy_retained=True)
            print("::warning::首次切流完成，旧版仍保留供既有连接/会话续接；不能证明排空，不自动停容器或复用槽位", file=sys.stderr)
            return False
        expected = self.state["slots"][old]["instance_id"]
        if self.state["phase"] == "retiring":
            self.finish_retirement(old,expected)
            return True
        started = self.state.get("drain_started_at",self.state.get("rollback_at",self.state.get("switched_at")))
        if self.force_after_window:
            require(isinstance(started,(int,float)) and started > 0, "缺少排空起始时间，不能推断强制退役期限")
        deadline = time.monotonic()+max(0,window-(time.time()-started)) if self.force_after_window else time.monotonic()+window
        while True:
            try:
                state = self.control(old)
            except Refused:
                if not self.force_after_window:
                    raise
                if time.monotonic() >= deadline:
                    self.force_retire_pending()
                    return True
                time.sleep(1)
                continue
            require(state["instance_id"] == expected, "旧实例身份改变，拒绝退役")
            if state["state"] == "active":
                self.control(old, "drain")
                self.save(phase="draining")
                continue
            elif state["state"] == "drained" and not self.old_workers_present():
                # retire 在应用内部原子封闭新工作；docker stop 只允许在此之后。
                self.save(phase="retiring")
                try:
                    self.control(old,"retire")
                except Refused:
                    # 即使响应丢失，也必须先核验应用落盘的封闭接入凭据。
                    pass
                self.finish_retirement(old,expected)
                return True
            if time.monotonic() >= deadline:
                if self.force_after_window:
                    self.force_retire_pending()
                    return True
                self.save(phase="drain_pending")
                print("::warning::旧实例/旧代理 worker 尚未排空，保留容器；禁止复用槽位", file=sys.stderr)
                return False
            time.sleep(1)

    def deploy(self, release, window=3600, legacy_window=1200, legacy_quiet=900):
        proof = inflight_protocol(release)
        # 首次代理切流仅自然排空。超时保留保护，必要时按实例另行授权 --retire-pending。
        if self.reseller254_guard(release) or self.reseller255_guard(release):
            self.force_after_window = False
        self.execution_release_sha = release["sha"]
        if self.config is None:
            self.initialize(release)
        require(not self.state.get("rollback") or self.state["phase"] == "stable", "回滚未完成，先用 --rollback 恢复，不改变当前流量")
        prepared_compose = None
        prepared_image = False
        prepared_release = self.state.get("prepared_release")
        if prepared_release and same_release(prepared_release,release):
            self.verify_release_image(release)
            prepared_image = True
        operation = self.state.get("legacy_retire_operation")
        if operation and self.state.get("pending"):
            if not same_release(operation["release"],release):
                old = self.state["pending"]
                require(self.state["phase"] == "legacy_retiring" and self.state["slots"][old].get("legacy")
                        and self.inspect("sub2api-"+old) is None, "候选已经启动，必须先恢复原发布")
                prepared_compose = self.preflight(release,needs_capacity=True)
                self.pull_release_image(release)
                operation = dict(operation,release=release,initiated_release=operation.get("initiated_release",operation["release"]))
                self.save(legacy_retire_operation=operation,prepared_release=release)
            self.retire_legacy_for_release(release)
            prepared_image = True
        # 未排空槽优先处理；即使本次发布不同镜像，也不允许覆盖正在服务的旧实例。
        if self.state.get("pending"):
            same = same_release(self.state.get("release", {}), release)
            if self.state["slots"][self.state["pending"]].get("legacy") and not same:
                prepared_compose = self.preflight(release,needs_capacity=True)
                self.pull_release_image(release)
                self.save(prepared_release=release)
                prepared_image = True
                self.wait_legacy_retire_gate(legacy_window,legacy_quiet)
                prepared_compose = self.preflight(release,needs_capacity=True)
                self.retire_legacy_for_release(release)
            elif not self.drain(window if same or self.force_after_window else 0):
                require(same, "旧槽仍有工作，本次部署未改变当前流量")
                return
        if self.state["slots"][self.state["active"]]["sha"] == release["sha"] and self.state["phase"] == "stable":
            require(self.state["slots"][self.state["active"]]["image"] == release["image"], "同一提交的镜像摘要发生变化")
            self.finish_migration_guards()
            return
        active = self.state["active"]
        slot = "green" if active == "blue" else "blue"
        current_release = self.state.get("release", {})
        require(self.state["phase"] == "stable" or same_release(current_release, release), "另一个发布未完成，必须先恢复同一发布")
        existing = self.inspect("sub2api-"+slot)
        compose = prepared_compose or self.preflight(release, needs_capacity=existing is None)
        if proof:
            self.check_inflight_redis(compose["services"]["sub2api"]["environment"])
        if self.state["phase"] == "stable":
            require(existing is None and slot not in self.state["slots"], "候选槽被占用")
            self.save(phase="preparing", generation=self.state.get("generation",0)+1, release=release, rollback=None)
        if existing is None:
            if not prepared_image:
                self.pull_release_image(release)
            path = self.render(slot, release, compose)
            self.prepare_inflight(slot, starting=True)
            self.run("docker", "compose", "-p", "sub2api-bg-"+slot, "-f", str(path), "up", "-d", "--no-build", "--no-deps", slot)
        else:
            require(existing["Config"]["Image"] == release["image"], "槽位镜像与发布不一致；拒绝重建")
        deadline = time.monotonic()+180
        while True:
            if release["migration_class"] == "expand":
                running = self.inspect("sub2api-"+slot)
                require(running and running.get("State", {}).get("Running"), "候选迁移启动失败，禁止自动重试或切流；旧实例保持服务")
            try:
                candidate = self.control(slot)
                if candidate["state"] in ("standby", "active"):
                    self.control(slot,"check")
                    synthetic = self.control(slot,"synthetic")
                    require("event: complete\ndata: ok" in synthetic, "合成流未完整结束")
                    break
            except Refused:
                if time.monotonic() >= deadline:
                    raise
            require(time.monotonic() < deadline, "候选未就绪，未切流")
            time.sleep(1)
        slots = dict(self.state["slots"])
        known = slots.get(slot)
        container_id = self.inspect("sub2api-"+slot)["Id"]
        require(not known or (known["instance_id"] == candidate["instance_id"] and known["container_id"] == container_id), "候选意外重启，停止自动恢复")
        slots[slot] = dict(container_id=container_id, instance_id=candidate["instance_id"], image=release["image"], sha=release["sha"], version=candidate["version"], capabilities=candidate.get("capabilities", []))
        self.save(slots=slots)
        if release["migration_class"] == "expand":
            self.run("docker", "update", "--restart=on-failure", "sub2api-"+slot)
        self.verify_migration_guards(release)
        self.switch(slot)
        if self.drain(window):
            self.finish_migration_guards()

    def verify_failed_candidate_database(self, release):
        # 仅处理本次 258 在启动解析阶段失败的候选。未知迁移必须单独审查恢复方式。
        entry = {"filename":"258_allow_8k_usage_log_image_size.sql",
                 "checksum":"ebd5b1ec2e90adb323e6979e74d5ea62d34066f98274c7cf2e9fee3a3ba0c89e",
                 "profile":"usage-log-image-size-258-v1"}
        require(release.get("migration_class") == "expand" and release.get("migration_policy") ==
                {"version":1,"migrations":[entry]}, "失败候选恢复仅批准未执行的迁移 258")
        old_check = "CHECK (((image_count <= 0) OR ((billing_mode)::text = 'video'::text) OR (COALESCE(video_count, 0) > 0) OR ((image_size IS NOT NULL) AND ((image_size)::text = ANY ((ARRAY['1K'::character varying, '2K'::character varying, '4K'::character varying, 'mixed'::character varying])::text[]))))) NOT VALID"
        sql = """BEGIN READ ONLY; SET LOCAL statement_timeout='5s';
SELECT json_build_object('valid',
    current_setting('server_version_num')::int/10000=18
    AND (SELECT encode(sha256(convert_to(string_agg(filename||':'||checksum,',' ORDER BY filename COLLATE "C"),'UTF8')),'hex')
         FROM public.schema_migrations)='4b60b0deb9be43e8763b72825c03e9e5e7ff8b87ad963696e33f4ab3b44b54f3'
    AND NOT EXISTS(SELECT 1 FROM public.schema_migrations WHERE filename='258_allow_8k_usage_log_image_size.sql')
    AND (SELECT count(*)=1 AND bool_and(NOT convalidated AND pg_get_constraintdef(oid)=%s)
         FROM pg_constraint WHERE conrelid='public.usage_logs'::regclass AND conname='usage_logs_image_billing_size_check'));
COMMIT;""" % ("'"+old_check.replace("'", "''")+"'")
        result = self.run("docker","exec","sub2api-postgres","sh","-c",
                          'exec psql -X -qAt -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-postgres}" -d "${POSTGRES_DB:-sub2api}" -c "$1"',
                          "failed-candidate",sql)
        require(json.loads(result.stdout).get("valid") is True, "失败候选已执行迁移或旧约束/账本漂移，禁止自动清理")

    def discard_failed_candidate(self, release, container_id):
        require(re.fullmatch(r"[a-f0-9]{64}",container_id or ""), "必须显式提供已核对的失败候选容器 ID")
        require(self.state["phase"] == "preparing" and not self.state.get("pending")
                and not self.state.get("rollback"), "仅允许恢复尚未切流的失败候选")
        require(same_release(self.state.get("release",{}),release), "恢复清单与原失败发布不符")
        active = self.state["active"]
        serving = self.state["slots"][active]
        slot = "green" if active == "blue" else "blue"
        require(set(self.state["slots"]) == {active}, "候选已登记就绪或存在旧槽，禁止清理")
        self.preflight(release,needs_capacity=False)
        live = self.inspect(self.container_name(active))
        require(live and live["Id"] == serving["container_id"] and live["State"]["Running"], "活动容器身份不符")
        snapshot = self.control(active)
        require(snapshot["instance_id"] == serving["instance_id"] and snapshot["state"] == "active"
                and not snapshot.get("sealed"), "活动实例身份或状态不符")
        self.control(active,"check")
        require(self.candidate_probe(active,serving["instance_id"]) and self.probe(serving["instance_id"]), "活动双入口不健康，禁止清理候选")
        require(Path(self.config["upstream_file"]).read_text() == self.proxy_config(active), "代理配置已改变，禁止清理候选")
        require(not os.path.lexists(self.root/"run"/(slot+".sock")), "候选管理 socket 存在，需单独核对生命周期")
        self.verify_failed_candidate_database(release)
        operation = self.state.get("failed_candidate_discard")
        previous = operation if operation and operation.get("completed_at") else None
        if previous:
            operation = None
        existing = self.inspect("sub2api-"+slot)
        if existing is not None:
            state = existing["State"]
            require(existing["Id"] == container_id and state.get("Status") == "exited" and not state.get("Running")
                    and state.get("ExitCode",0) != 0 and not state.get("OOMKilled") and existing.get("RestartCount") == 0,
                    "候选 ID、停止状态或退出原因不符，禁止清理")
            config = existing["Config"]
            env = dict(item.split("=",1) for item in config["Env"] if "=" in item)
            require(config["Image"] == release["image"] and config.get("Labels",{}).get("org.opencontainers.image.revision") == release["sha"]
                    and env.get("LIFECYCLE_MODE") == "standby" and env.get("LIFECYCLE_SOCKET") == "/run/sub2api/"+slot+".sock"
                    and json.loads(env.get("SUB2API_BLUE_GREEN_MIGRATIONS","null")) == release["migration_policy"]
                    and existing["HostConfig"]["RestartPolicy"]["Name"] == "no", "失败候选镜像、启动策略或迁移清单不符")
            self.mount("sub2api-"+slot,self.directory/"data","/app/data")
            logged = self.run("docker","logs",container_id)
            logs = logged.stdout+logged.stderr
            known_migration_failures = (
                "蓝绿专项迁移未经批准", "蓝绿 258 无法立即获锁", "蓝绿 258 原始迁移失败",
                "蓝绿 258 旧账本、用量表结构或触发器不符", "蓝绿 258 图片尺寸约束漂移",
                "蓝绿 258 已有迁移记录，拒绝覆盖", "蓝绿 258 无法确认用量表未重写",
                "蓝绿 258 新约束不符", "蓝绿 258 迁移账本漂移",
            )
            require(any(reason in logs for reason in known_migration_failures), "失败原因不属于已审查的迁移 258，禁止清理候选")
            if operation is None:
                operation = dict(container_id=container_id,slot=slot,release_sha=release["sha"],image=release["image"],
                                 active_container_id=serving["container_id"],active_instance_id=serving["instance_id"],
                                 exit_code=state["ExitCode"],oom_killed=False,logs_sha256=hashlib.sha256(logs.encode()).hexdigest(),
                                 prepared_at=time.time())
                history = list(self.state.get("failed_candidate_discards",[]))
                if previous:
                    history.append(previous)
                self.save(failed_candidate_discard=operation,failed_candidate_discards=history)
        require(operation and operation["container_id"] == container_id and operation["slot"] == slot
                and operation["release_sha"] == release["sha"] and operation["image"] == release["image"]
                and operation["active_container_id"] == serving["container_id"]
                and operation["active_instance_id"] == serving["instance_id"], "失败候选恢复记录不符")
        if existing is not None:
            # 只移除已停止且已核验的精确 ID，不停止容器，不触碰数据目录。
            self.run("docker","rm",container_id)
        require(self.inspect("sub2api-"+slot) is None, "失败候选尚未释放")
        require(self.candidate_probe(active,serving["instance_id"]) and self.probe(serving["instance_id"]), "清理后活动双入口不健康")
        self.save(phase="stable",release={},prepared_release=None,last_error=None,
                  failed_candidate_discard=dict(operation,completed_at=time.time()))


class HealthObserver:
    """无付费调用的双入口连续探针；错误如实记录，不重放客户请求。"""
    def __init__(self):
        self.stop = threading.Event()
        self.results = {name:{"requests":0,"errors":[]} for name in VHOSTS}
        self.thread = threading.Thread(target=self.observe, daemon=True)

    def observe(self):
        while not self.stop.is_set():
            for name,(host,port) in VHOSTS.items():
                result = subprocess.run(["curl","--silent","--show-error","--max-time","3","--http2","--resolve",f"{host}:{port}:127.0.0.1",*probe_tls(host),"-o","/dev/null","-w","%{http_code}",f"https://{host}:{port}/health"],capture_output=True,text=True)
                sample = self.results[name]
                sample["requests"] += 1
                if result.returncode or result.stdout != "200":
                    sample["errors"].append({"at":time.time(),"curl_exit":result.returncode,"status":result.stdout})
            self.stop.wait(1)

    def finish(self):
        self.stop.set()
        self.thread.join()
        return self.results


def validate_release_checks(release):
    mode = release.get("validation_mode", "ci")
    require(mode in ("ci", "local"), "未知发布验收模式")
    if mode == "ci":
        require(re.fullmatch(r"[a-zA-Z0-9._/:-]+@sha256:[a-f0-9]{64}", release["image"]), "必须使用固定镜像摘要")
        require(release.get("ci_sha") == release["sha"] and release.get("ci") == "success" and release.get("security") == "success", "固定提交的 CI/Security Scan 未通过")
        return
    require(re.fullmatch(r"sha256:[a-f0-9]{64}", release["image"]), "本地发布需要不可变镜像ID")
    require(release.get("ci") == "not_run" and release.get("security") == "not_run", "本地验收不得声称CI成功")
    report = release.get("local_validation", {})
    require(report.get("version") == 1 and report.get("sha") == release["sha"], "本地验收提交不符")
    checks = report.get("checks", {})
    require(set(checks) == {"backend", "database", "race", "frontend", "bluegreen"}, "本地验收项目不完整")
    for name, item in checks.items():
        require(item.get("exit_code") == 0 and item.get("command") and re.fullmatch(r"[a-f0-9]{64}", item.get("log_sha256", "")), "本地验收未通过："+name)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--directory", required=True)
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument("--release", help="固定 SHA、digest、CI 及迁移兼容性验收记录")
    action.add_argument("--snapshot", action="store_true", help="只读已有状态或旧单实例基线")
    action.add_argument("--rollback", action="store_true", help="回切尚未退役的保留实例并排空新实例")
    action.add_argument("--legacy-retire-check", action="store_true", help="观察一次性旧版退役门禁，不停止容器")
    action.add_argument("--retire-pending", action="store_true", help="仅处理已切流的待退役槽，不发布或切流")
    action.add_argument("--discard-failed-candidate", help="原失败清单，仅清理迁移 258 未执行且未就绪的已停止候选")
    parser.add_argument("--candidate-container", help="经核对的失败候选完整容器 ID")
    parser.add_argument("--window", type=int, default=3600, help="排空观察秒数；强制策略按首次切流时间累计")
    parser.add_argument("--force-after-window", action="store_true", help="观察超时后强制停止旧实例，可能中断请求及用量收尾")
    parser.add_argument("--legacy-window", type=int, default=1200, help="旧版退役门禁最长观察秒数")
    parser.add_argument("--legacy-quiet", type=int, default=900, help="旧版客户路径持续静默秒数")
    args = parser.parse_args()
    root = Path(args.directory).resolve()/"blue-green"
    if args.snapshot:
        print(json.dumps(Deployment(args.directory).state, ensure_ascii=False))
        return
    require(str(Path(args.directory).resolve()) == "/root/proj/sub2api/deploy", "发布目标目录不匹配")
    root.mkdir(exist_ok=True, mode=0o700)
    with (root/"deploy.lock").open("a") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError as error:
            raise Refused("已有服务器发布正在执行，不自动取消它") from error
        deployment = Deployment(args.directory)
        deployment.force_after_window = args.force_after_window
        if args.legacy_retire_check:
            report = deployment.wait_legacy_retire_gate(args.legacy_window,args.legacy_quiet)
            print(json.dumps(report,ensure_ascii=False))
            return
        observer = HealthObserver()
        observer.thread.start()
        try:
            require(args.window >= 0, "观察窗口不能为负数")
            if args.discard_failed_candidate:
                require(not args.force_after_window, "失败候选清理不接受强退参数")
                deployment.discard_failed_candidate(json.loads(Path(args.discard_failed_candidate).read_text()),args.candidate_container)
            elif args.retire_pending:
                if deployment.drain(args.window):
                    deployment.finish_migration_guards()
            elif args.rollback:
                deployment.rollback(args.window)
            else:
                deployment.deploy(json.loads(Path(args.release).read_text()), args.window, args.legacy_window, args.legacy_quiet)
        except Exception as error:
            if (root/"config.json").is_file():
                deployment.save(last_error=str(error))
            raise
        finally:
            atomic_write(root/"observation.json", json.dumps(observer.finish(), ensure_ascii=False, indent=2))


if __name__ == "__main__":
    try:
        main()
    except (Refused, OSError, ValueError, KeyError) as error:
        print("发布安全停止："+str(error), file=sys.stderr)
        sys.exit(1)
