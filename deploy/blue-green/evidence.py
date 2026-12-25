#!/usr/bin/env python3
"""在 Actions 中绑定固定提交、已完成门禁、镜像摘要和当前迁移基线。"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import urllib.parse
import urllib.request

REQUIRED = {
    "backend-ci.yml": {"shell", "test", "stream-race", "frontend", "golangci-lint", "lifecycle-race", "redis-inflight", "bluegreen-protocol", "release-helpers"},
    "security-scan.yml": {"backend-security", "frontend-security"},
}
MIGRATION_PATHS = ["backend/migrations", "backend/ent/schema"]
APPROVALS_PATH = "deploy/blue-green/expand-approvals.json"
IMAGE257_BASE = "e0f4be71c6933995988cc9bfbb0fdd8fa14dd261"
IMAGE257_PROFILE = "group-image-price-257-v1"
IMAGE257_FILE = "257_group_image_price_8k.sql"
IMAGE258_BASE = "07b6c8c81bc1230211b049e988c0b1952b241fbb"
IMAGE258_PROFILE = "usage-log-image-size-258-v1"
IMAGE258_FILE = "258_allow_8k_usage_log_image_size.sql"
IMAGE258_LEGACY_PATHS = {
    "backend/internal/service/image_billing_size.go",
    "backend/internal/service/billing_service.go",
    "backend/internal/repository/usage_log_repo_insert.go",
}
IMAGE257_SCHEMA = {
    "path": "backend/ent/schema/group.go",
    "from_checksum": "b9f8f7a526d57f223f5ad4edd4edc18e71b77d7d2b7736d9e8f24939a7830441",
    "to_checksum": "4b18f0627f19b2b88551b5dd33d1831123781847f0aa3235258d65b7744185c3",
}
IMAGE257_LEGACY_PATHS = {
    "backend/ent/group/group.go", "backend/ent/group_query.go", "backend/ent/group_create.go",
    "backend/ent/group_update.go", "backend/internal/repository/group_repo.go",
    "backend/internal/service/group.go", "backend/internal/service/billing_service.go",
    "backend/internal/service/api_key_auth_cache_impl.go",
}
MONITOR243_BASE = "f10215afff37d9650528ad37df6b0675c4a7a402"
MONITOR243_PROFILE = "monitor-provider-guarded-243-v1"
MONITOR243_FILE = "243_ollama_cloud_channel_monitor_provider.sql"
MONITOR243_SCHEMAS = [
    {"path": "backend/ent/schema/channel_monitor.go",
     "from_checksum": "716c26341ca3244eb57874d063cef61b837150b4acf74e4af4dd505c19062ccc",
     "to_checksum": "6d752e7dd3220d455bfd1793aa63ca2e77df0affda2b2896000de72d63ea6392"},
    {"path": "backend/ent/schema/channel_monitor_request_template.go",
     "from_checksum": "b062d5b7ac9625de4eeb4ff25099d8da937399f5c6de88287af3679b5890749a",
     "to_checksum": "9bd6db4fe84efbff617893985d2e1bc981f96fbe433ec1ba846638c835e54020"},
]
MONITOR243_LEGACY_PATHS = {
    "backend/internal/repository/channel_monitor_repo.go", "backend/internal/repository/channel_monitor_template_repo.go",
    "backend/internal/service/channel_monitor_service.go", "backend/internal/service/channel_monitor_template_service.go",
    "backend/internal/service/channel_monitor_runner.go", "backend/ent/channelmonitor.go", "backend/ent/channelmonitorrequesttemplate.go",
}
ULTRAFAST252_BASE = "335710cc79789e337f3bd8f0c8511afdd08fd004"
ULTRAFAST252_PROFILE = "channel-ultrafast-guarded-252-v1"
ULTRAFAST252_FILE = "252_channel_pricing_ultrafast_multiplier.sql"
ULTRAFAST252_LEGACY_PATHS = {
    "backend/internal/repository/channel_repo.go", "backend/internal/repository/channel_repo_pricing.go",
    "backend/internal/repository/channel_repo_account_stats_pricing.go",
    "backend/internal/service/channel_service.go", "backend/internal/handler/admin/channel_handler.go",
}
ROLLUP251_BASE = "9f2de1742f034c0f1019feb0792cf43a3595d05c"
ROLLUP251_PROFILE = "group-rollup-251-252-v1"
ROLLUP251_FILES = {
    "251_group_force_openai_ultrafast.sql": "d78e605d4fc2038c57f620dff398022823a850ea8994b129b50774ac49e20af1",
    "251_group_usage_rollup_nonblocking_build.sql": "5b6e9b57f9b354a96c6870185c034db8adc7def944efcddf654e39cd97770718",
    "252_group_usage_rollup_current_insert_nonblocking.sql": "b9c27f1710131a16937b7c5a42fea3be51650b1412dd963c8938aca4af6d0e58",
}
ROLLUP251_SCHEMA = {
    "path": "backend/ent/schema/group.go",
    "from_checksum": "e7b69fe98e8570cf9992f8cebfab97eed8b16d77ff612749a3eb748ba74cb6d3",
    "to_checksum": "b9f8f7a526d57f223f5ad4edd4edc18e71b77d7d2b7736d9e8f24939a7830441",
}
ROLLUP251_LEGACY_PATHS = {
    "backend/ent/schema/group.go", "backend/ent/group/group.go", "backend/internal/repository/group_repo.go",
    "backend/internal/repository/custom_group_usage_rollup_repo.go", "backend/internal/repository/usage_cleanup_repo.go",
    "backend/internal/repository/usage_log_repo_insert.go", "backend/internal/repository/usage_log_repo_query.go",
}
CACHE250_BASE = "1ab1977341093ae2c97854c729173eb9a0294cc6"
CACHE250_PROFILE = "openai-cache-249-250-v1"
CACHE250_FILES = {
    "249_add_usage_logs_api_key_cost_index_notx.sql": "94f124c3e50405f7b75746885111a4f662c331985a697de46fe946a17ff1f7d9",
    "250_openai_cache_write_ttl.sql": "532551ce7aee86b2ee0a78d397d422424ceed4051e31d5f542277c80c21b8b98",
}
CACHE250_SCHEMA = {
    "path": "backend/ent/schema/usage_log.go",
    "from_checksum": "db5331016a7c63df52da7dc1ee9b240234cf287a9d10446c12d20c6c25b71a32",
    "to_checksum": "10cd7bf0fd17f3eef70fb95ce5a6332bb199ad0abfab9217907c58229ef40f38",
}
CACHE250_LEGACY_PATHS = {
    "backend/ent/schema/usage_log.go", "backend/ent/usagelog/usagelog.go",
    "backend/internal/repository/usage_log_repo_insert.go", "backend/internal/repository/usage_log_repo_query.go",
    "backend/internal/repository/channel_repo_pricing.go", "backend/internal/repository/channel_repo_account_stats_pricing.go",
}
MCP249_BASE = "d2fa2526803acf275a0e560fb5f5ce5cdb1e56ea"
MCP249_PROFILE = "mcp-oauth-additive-249-v1"
MCP249_FILE = "249_mcp_oauth.sql"
IMAGE248_BASE = "9796796638ea87226bcc5d936033ae53bfedc313"
IMAGE248_PROFILE = "image-count-additive-248-v1"
IMAGE248_FILE = "248_group_image_count_billing.sql"
IMAGE248_SCHEMA = {
    "path": "backend/ent/schema/group.go",
    "from_checksum": "c9e1e2ef48143693fc9cba92e123998d7b508d50b79ea735164d56d56afa4776",
    "to_checksum": "e7b69fe98e8570cf9992f8cebfab97eed8b16d77ff612749a3eb748ba74cb6d3",
}
MODEL_QUALITY_BASE = "49e3f64067f5a3340d8e9ae1c561c808206273dd"
MODEL_QUALITY_PROFILE = "model-quality-additive-246-v1"
RELEASE260_BASE = "52c45a51b5f221728c3b7d3d39b83c9f86c81c22"
RELEASE260_PROFILE = "gemini-scoped-246-247-v1"
RELEASE260_FILES = {
    "246_enable_gemini_image_generation_groups.sql": "87267be7ab657173768989e2b0b105c5569c5930a7f1ed124f4cf81e5198297c",
    "247_scoped_admin_api_keys.sql": "03445774e2dfad32da9e23279193d1bca02953896bc3d3b8a87ba0b36b6ed577",
}
QUALITY_V2_BASE = "3d5d7724c42bbfd712220b901205f7ce175fdc3d"
QUALITY_V2_PROFILE = "model-quality-v2-guarded-253-v1"
QUALITY_V2_FILE = "253_model_quality_v2.sql"
RESELLER254_BASE = "aabb613b9f95ebc6b921049d7052a8db1b74f346"
RESELLER254_PROFILE = "reseller-guarded-254-v1"
RESELLER254_FILE = "254_resellers.sql"
RESELLER254_LEGACY_PATHS = {
    "backend/internal/repository/usage_billing_repo.go",
    "backend/internal/repository/usage_billing_batch_repo.go",
    "backend/internal/repository/batch_image_repo.go",
    "backend/internal/repository/user_repo.go",
    "backend/internal/repository/user_group_rate_repo.go",
    "backend/internal/repository/group_repo.go",
    "backend/internal/service/admin_user.go",
    "backend/internal/service/gateway_usage_billing.go",
    "backend/internal/service/openai_gateway_usage.go",
    "backend/internal/service/batch_image_billing_hold.go",
    "backend/internal/service/batch_image_public.go",
    "backend/ent/user/user.go",
    "backend/ent/group/group.go",
}
RESELLER255_BASE = "db7ae3ba8b89f1f38a70f13fa0bd2ca4b51836c0"
RESELLER255_PROFILE = "reseller-pricing-guarded-255-v1"
RESELLER255_FILE = "255_reseller_group_pricing.sql"
RESELLER255_LEGACY_PATHS = {
    'backend/internal/repository/reseller_billing.go',
    'backend/internal/repository/user_group_rate_repo.go',
    'backend/internal/service/reseller.go',
    'backend/internal/service/user_group_rate_resolver.go',
    'backend/internal/repository/usage_billing_repo.go',
    'backend/internal/repository/usage_billing_batch_repo.go',
    'backend/internal/repository/batch_image_repo.go',
    'backend/internal/repository/user_repo.go',
    'backend/internal/repository/group_repo.go',
    'backend/internal/service/admin_user.go',
    'backend/internal/service/gateway_usage_billing.go',
    'backend/internal/service/openai_gateway_usage.go',
    'backend/internal/service/batch_image_billing_hold.go',
    'backend/internal/service/batch_image_public.go',
    'backend/internal/service/reseller_reports.go',
}
SPECIAL_MIGRATIONS = {
    IMAGE257_FILE: (IMAGE257_PROFILE, "374502b6fb23349053fa71cb9ee73f51c6ea3f9d1544df1344cf5e374398579c"),
    IMAGE258_FILE: (IMAGE258_PROFILE, "ebd5b1ec2e90adb323e6979e74d5ea62d34066f98274c7cf2e9fee3a3ba0c89e"),
    RESELLER255_FILE: (RESELLER255_PROFILE, "a0e991ef146b95eb12ca41aa13a038c6d9f323494440d34b0012e20671aec82c"),
    RESELLER254_FILE: (RESELLER254_PROFILE, "b3c10907295b0ada3442622ebde05abaf76e3ffcabd1f13e5a7b0c124b3ec4e5"),
    MONITOR243_FILE: (MONITOR243_PROFILE, "6d5c11e66f256cda8bd9faa0ae57cf30f06f62beb9341490a54e81e93c81cf5c"),
    QUALITY_V2_FILE: (QUALITY_V2_PROFILE, "6c21f152ee5f10f0a846f5957f749df19d8af64fe0760a831640a317604bb200"),
    ULTRAFAST252_FILE: (ULTRAFAST252_PROFILE, "458752b3523254ee60ab4a821261ab64df9216a6f208c1960e7b816f8c7cfd1d"),
    MCP249_FILE: (MCP249_PROFILE, "751a1dcee6108afcecbd580b6e3140cca3480853fecd2174861b02f3a71e54a1"),
    IMAGE248_FILE: (IMAGE248_PROFILE, "a872dde339b19f311feb5fa6fd85c8ff7b11d69794c35a18e2086d9846b3499c"),
    "246_model_quality.sql": (MODEL_QUALITY_PROFILE, "1bb3d0dd89a9e48f4c524f306b3c248873581b6a33aa1f37f1e24fc3caab545e"),
    "242_drop_platform_check_constraints.sql": ("platform-guarded-242-v1", "a7725f31f637208d200e0f37d5270e9f263743d99fa9e4f1bb9a7387e8be5a61"),
    "239_channel_reasoning_effort_multipliers.sql": ("reasoning-empty-239-v1", "66feb546785dfa385d8efd268a40276cd8ffdb0cead7026cd79e339a3b69edf1"),
    "240_affiliate_ledger_operation_id.sql": ("affiliate-operation-240-v1", "3823bfea5f64feb58f5fcebc341c6877eaefc97834b4cd652c8e83ad08ed78da"),
    "241_add_payment_order_bonus_amount.sql": ("bonus-existing-241-v1", "18b6a524a9873d3e4a45e6f9bd03b6e69f4384b701825c659817e017f2e8244f"),
    "241_add_typesafe_platform.sql": ("platform-guarded-241-v1", "b6559525bf8d0b5d7c617e7415944f0d1fae8c408e9131ace84139795f66dcd2"),
}
UPSTREAM216_BASE = "aa3fc09e3009a307e37f2b244aea4c81b1e631a3"
UPSTREAM216_PROFILE = "upstream216-additive-v1"
UPSTREAM216_FILES = {
    "242_group_i18n.sql": "e81c6818cc806bc54365c993f4cec1634f16a311451faf5cb1a875a1358774cd",
    "243_gemini_cached_contents.sql": "2d345cff5c64b01e705f04ec972e5d5ec3d618fe71dc7d45bc80fdd38c6a89d5",
    "244_gemini_cached_contents_channel_usage.sql": "9072cb37752a23c3a29cc0330a69837f09c5102375ee053d7bccf14634d3da29",
    "245_gemini_cached_contents_mutation_lease.sql": "75434a7beeb8aad09b3339708ed520604d153e99c7fe680a376e8c958aadb1e8",
}
SPECIAL_MIGRATIONS.update({name: (UPSTREAM216_PROFILE, digest) for name, digest in UPSTREAM216_FILES.items()})
SPECIAL_MIGRATIONS.update({name: (RELEASE260_PROFILE, digest) for name, digest in RELEASE260_FILES.items()})
SPECIAL_MIGRATIONS.update({name: (CACHE250_PROFILE, digest) for name, digest in CACHE250_FILES.items()})
SPECIAL_MIGRATIONS.update({name: (ROLLUP251_PROFILE, digest) for name, digest in ROLLUP251_FILES.items()})
UPSTREAM216_SCHEMA = {
    "path": "backend/ent/schema/group.go",
    "from_checksum": "ab46f4e37b0287cd795622eb89d5841f76838c9dccedf88361e27fc045ea4881",
    "to_checksum": "c9e1e2ef48143693fc9cba92e123998d7b508d50b79ea735164d56d56afa4776",
}
PLATFORM_SCHEMA = {
    "path": "backend/ent/schema/user_platform_quota.go",
    "from_checksum": "88511bf2651dcde080ecb915e7ee699bfb93a5ff6df66e6ea4ba0cc229ea00d3",
    "to_checksum": "1b62bc2d0d95a67b4908d7615c032e0376d0ae890f15ca3f7019f0f2a75521a4",
}
ADD_COLUMN = re.compile(
    r"ALTER\s+TABLE\s+([a-z_][a-z0-9_]*)\s+ADD\s+COLUMN\s+IF\s+NOT\s+EXISTS\s+"
    r"([a-z_][a-z0-9_]*)\s+(jsonb|text|boolean|smallint|integer|bigint|uuid)\s*;", re.I)

PLATFORM242_SCHEMAS = [
    {
        "path": "backend/ent/schema/user_platform_quota.go",
        "from_checksum": "1b62bc2d0d95a67b4908d7615c032e0376d0ae890f15ca3f7019f0f2a75521a4",
        "to_checksum": "6f4fbb9b052bc3dcc7bcb89c898712063e51851ff0afcea012bcd345bbe7ab86"
    },
    {
        "path": "backend/ent/schema/composite_model_route.go",
        "from_checksum": "1334a714ec4e7efbb9686b94086c26a3d72af4660e7521af528dfe3968255633",
        "to_checksum": "cc2e48c8fe7305805f106de7b8cec77a94aee3650cb0009ae5d60cba2434f6d6"
    }
]


def reviewed_monitor243_schemas(base, sha, changed, git):
    lines = {line for line in changed.splitlines()
             if not re.fullmatch(r"[AM]\tbackend/migrations/[a-zA-Z0-9_]+_test\.go", line)}
    expected = {"A\tbackend/migrations/" + MONITOR243_FILE}
    expected.update("M\t" + item["path"] for item in MONITOR243_SCHEMAS)
    require(base == MONITOR243_BASE and lines == expected, "243仅覆盖v0.1.274、固定监控迁移及两处Ent差异")
    for item in MONITOR243_SCHEMAS:
        for revision, key in ((base, "from_checksum"), (sha, "to_checksum")):
            require(checksum(git("show", revision+":"+item["path"])) == item[key], "243监控Ent固定摘要不符")


def reviewed_cache250_schema(base, sha, changed, git):
    lines = {line for line in changed.splitlines()
             if not re.fullmatch(r"[AM]\tbackend/migrations/[a-zA-Z0-9_]+_test\.go", line)}
    expected = {"A\tbackend/migrations/"+name for name in CACHE250_FILES}
    expected.add("M\t"+CACHE250_SCHEMA["path"])
    require(base == CACHE250_BASE and lines == expected, "249/250仅覆盖v0.1.267到两条固定迁移及用量Ent差异")
    for revision, key in ((base, "from_checksum"), (sha, "to_checksum")):
        require(checksum(git("show", revision+":"+CACHE250_SCHEMA["path"])) == CACHE250_SCHEMA[key], "249/250用量Ent固定摘要不符")


def reviewed_rollup251_schema(base, sha, changed, git):
    lines = {line for line in changed.splitlines()
             if not re.fullmatch(r"[AM]\tbackend/migrations/[a-zA-Z0-9_]+_test\.go", line)}
    expected = {"A\tbackend/migrations/"+name for name in ROLLUP251_FILES}
    expected.add("M\t"+ROLLUP251_SCHEMA["path"])
    require(base == ROLLUP251_BASE and lines == expected, "251/252仅覆盖v0.1.268、三条原SQL和固定分组Ent差异")
    for revision, key in ((base, "from_checksum"), (sha, "to_checksum")):
        require(checksum(git("show", revision+":"+ROLLUP251_SCHEMA["path"])) == ROLLUP251_SCHEMA[key],
                "251/252分组Ent固定摘要不符")


def reviewed_image257_schema(base, sha, changed, git):
    expected = {"A\tbackend/migrations/"+IMAGE257_FILE, "M\t"+IMAGE257_SCHEMA["path"]}
    require(base == IMAGE257_BASE and set(changed.splitlines()) == expected,
            "257 仅覆盖生产 v0.1.285、原始 8K 单价迁移和固定分组 Ent 差异")
    for revision, key in ((base, "from_checksum"), (sha, "to_checksum")):
        require(checksum(git("show", revision+":"+IMAGE257_SCHEMA["path"])) == IMAGE257_SCHEMA[key],
                "257 分组 Ent 摘要不符")


def reviewed_image248_schema(base, sha, changed, git):
    lines = {line for line in changed.splitlines()
             if not re.fullmatch(r"[AM]\tbackend/migrations/[a-zA-Z0-9_]+_test\.go", line)}
    require(base == IMAGE248_BASE and lines == {
        "A\tbackend/migrations/" + IMAGE248_FILE, "M\t" + IMAGE248_SCHEMA["path"]
    }, "248专项仅覆盖v0.1.261、原始SQL和固定分组Ent差异")
    for ref, key in ((base, "from_checksum"), (sha, "to_checksum")):
        require(checksum(git("show", ref+":"+IMAGE248_SCHEMA["path"])) == IMAGE248_SCHEMA[key],
                "248专项分组Ent摘要不符")


def reviewed_platform242_schemas(base, sha, changed, git):
    lines = changed.splitlines()
    require("A\tbackend/migrations/242_drop_platform_check_constraints.sql" in lines
            and all("M\t" + item["path"] in lines for item in PLATFORM242_SCHEMAS), "242原SQL与两处固定Ent差异必须同时存在")
    for item in PLATFORM242_SCHEMAS:
        for ref, key in ((base, "from_checksum"), (sha, "to_checksum")):
            require(checksum(git("show", ref+":"+item["path"])) == item[key], "242专项Ent差异摘要不符")


def reviewed_platform_schema(base, sha, changed, git):
    require("A\tbackend/migrations/241_add_typesafe_platform.sql" in changed.splitlines()
            and "M\t" + PLATFORM_SCHEMA["path"] in changed.splitlines(), "241平台SQL与固定Ent差异必须同时存在")
    for ref, key in ((base, "from_checksum"), (sha, "to_checksum")):
        require(checksum(git("show", ref+":"+PLATFORM_SCHEMA["path"])) == PLATFORM_SCHEMA[key], "241专项Ent差异摘要不符")


def reviewed_upstream216_schema(base, sha, changed, git):
    required = {"A\tbackend/migrations/" + name for name in UPSTREAM216_FILES}
    required.add("M\t" + UPSTREAM216_SCHEMA["path"])
    require(base == UPSTREAM216_BASE and required <= set(changed.splitlines()),
            "0.2.16专项必须绑定v0.1.254、四条原SQL和固定分组Ent差异")
    for ref, key in ((base, "from_checksum"), (sha, "to_checksum")):
        require(checksum(git("show", ref+":"+UPSTREAM216_SCHEMA["path"])) == UPSTREAM216_SCHEMA[key],
                "0.2.16专项分组Ent摘要不符")


def require(value, message):
    if not value:
        raise RuntimeError(message)


def checked_run(runs, sha, required, jobs):
    # tag 本身可能正在跑第二次 CI；使用同一不可变提交已经完成的分支门禁。
    for run in sorted(runs, key=lambda item: item["id"], reverse=True):
        if run.get("head_sha") != sha or run.get("event") != "push" or run.get("status") != "completed" or run.get("conclusion") != "success":
            continue
        results = {job["name"]: job for job in jobs(run)}
        if required <= results.keys() and all(results[name].get("conclusion") == "success" for name in required):
            return {"run_id": run["id"], "attempt": run.get("run_attempt", 1), "sha": sha, "jobs": sorted(required), "url": run["html_url"]}
    raise RuntimeError("固定提交缺少全部成功且未跳过的 CI/安全门禁")


def checksum(content):
    return hashlib.sha256(content.strip().encode("utf-8")).hexdigest()


def additive_column(content):
    # 只识别完整的受限语法，不把通用 SQL 的前缀匹配当作兼容证明。
    sql = "\n".join(line for line in content.splitlines() if not line.lstrip().startswith("--")).strip()
    match = ADD_COLUMN.fullmatch(sql)
    require(match is not None, "仅允许单条新增可空字段，禁止默认值、约束、回填及其他 SQL")
    table, column, data_type = (value.lower() for value in match.groups())
    require(len(table) <= 63 and len(column) <= 63 and not table.startswith("pg_"), "字段或表名超出审批范围")
    return {"table": table, "column": column, "data_type": data_type}


def migration_evidence(base, sha, git):
    require(re.fullmatch(r"[a-f0-9]{40}", base), "活动提交无效")
    git("cat-file", "-e", base+"^{commit}")
    changed = git("diff", "--no-renames", "--name-status", base, sha, "--", *MIGRATION_PATHS).strip()
    policy = {"version": 1, "migrations": []}
    result = {"compatible_from": base, "migration_class": "none", "rollback_compatible": True, "migration_policy": policy}
    if not changed:
        return result
    image257 = "A\tbackend/migrations/"+IMAGE257_FILE in changed.splitlines()
    if image257:
        reviewed_image257_schema(base, sha, changed, git)
    approvals = None
    for line in changed.splitlines():
        fields = line.split("\t")
        require(len(fields) == 2, "迁移差异格式不受支持")
        status, path = fields
        if image257 and status == "M" and path == IMAGE257_SCHEMA["path"]:
            continue
        if status == "M" and path in {item["path"] for item in MONITOR243_SCHEMAS}:
            reviewed_monitor243_schemas(base, sha, changed, git)
            continue
        if status == "M" and path == ROLLUP251_SCHEMA["path"] and "A\tbackend/migrations/251_group_force_openai_ultrafast.sql" in changed.splitlines():
            reviewed_rollup251_schema(base, sha, changed, git)
            continue
        if status == "M" and path == CACHE250_SCHEMA["path"]:
            reviewed_cache250_schema(base, sha, changed, git)
            continue
        if status == "M" and path == IMAGE248_SCHEMA["path"] and "A\tbackend/migrations/" + IMAGE248_FILE in changed.splitlines():
            reviewed_image248_schema(base, sha, changed, git)
            continue
        if status == "M" and path == UPSTREAM216_SCHEMA["path"]:
            reviewed_upstream216_schema(base, sha, changed, git)
            continue
        if status == "M" and path in {item["path"] for item in PLATFORM242_SCHEMAS} and "A\tbackend/migrations/242_drop_platform_check_constraints.sql" in changed.splitlines():
            reviewed_platform242_schemas(base, sha, changed, git)
            continue
        if status == "M" and path == PLATFORM_SCHEMA["path"]:
            reviewed_platform_schema(base, sha, changed, git)
            continue
        if status in ("A", "M") and re.fullmatch(r"backend/migrations/[a-zA-Z0-9_]+_test\.go", path):
            continue
        require(status == "A" and re.fullmatch(r"backend/migrations/[0-9][a-zA-Z0-9_]+\.sql", path),
                "迁移门禁拒绝修改历史 SQL、删除、重命名、Ent schema 或其他未知文件")
        content = git("show", sha+":"+path)
        filename = path.rsplit("/", 1)[1]
        special = SPECIAL_MIGRATIONS.get(filename)
        if special:
            require(checksum(content) == special[1], "专项迁移固定 SQL 摘要不符")
            contract = {"profile": special[0]}
            if special[0] == IMAGE258_PROFILE:
                migration_lines = {item for item in changed.splitlines()
                                   if not re.fullmatch(r"[AM]\tbackend/migrations/[a-zA-Z0-9_]+_test\.go", item)}
                require(base == IMAGE258_BASE and migration_lines == {"A\t" + path},
                        "258专项仅覆盖生产v0.1.287及固定8K用量约束迁移")
            if special[0] == MONITOR243_PROFILE:
                reviewed_monitor243_schemas(base, sha, changed, git)
            if special[0] == RESELLER255_PROFILE:
                require(base == RESELLER255_BASE and changed.splitlines() == ["A\t"+path], "255 仅覆盖 v0.1.279 和唯一原始分组成本迁移")
            if special[0] == RESELLER254_PROFILE:
                require(base == RESELLER254_BASE and changed.splitlines() == ["A\t"+path], "254 仅覆盖 v0.1.278 和唯一原始代理迁移")
            if special[0] == QUALITY_V2_PROFILE:
                require(base == QUALITY_V2_BASE and changed.splitlines() == ["A\t"+path], "253专项仅覆盖固定生产基线和新版检测迁移")
            if special[0] == ULTRAFAST252_PROFILE:
                require(base == ULTRAFAST252_BASE and all(item == "A\t"+path
                    or re.fullmatch(r"[AM]\tbackend/migrations/[a-zA-Z0-9_]+_test\.go", item)
                    for item in changed.splitlines()), "252专项仅覆盖v0.1.269及原始渠道Ultrafast迁移")
            if special[0] == ROLLUP251_PROFILE:
                reviewed_rollup251_schema(base, sha, changed, git)
            if special[0] == CACHE250_PROFILE:
                reviewed_cache250_schema(base, sha, changed, git)
            if special[0] == MCP249_PROFILE:
                require(base == MCP249_BASE and all(item == "A\t"+path
                    or re.fullmatch(r"[AM]\tbackend/migrations/[a-zA-Z0-9_]+_test\.go", item)
                    for item in changed.splitlines()), "249专项仅覆盖v0.1.265到原始MCP OAuth迁移")
            if special[0] == IMAGE248_PROFILE:
                reviewed_image248_schema(base, sha, changed, git)
            if special[0] == RELEASE260_PROFILE:
                migration_lines = {item for item in changed.splitlines()
                                   if not re.fullmatch(r"[AM]\tbackend/migrations/[a-zA-Z0-9_]+_test\.go", item)}
                require(base == RELEASE260_BASE and migration_lines == {
                    "A\tbackend/migrations/" + name for name in RELEASE260_FILES
                }, "246/247专项仅覆盖v0.1.259到完整两条固定迁移，不允许其他SQL或Ent差异")
            if special[0] == MODEL_QUALITY_PROFILE:
                require(base == MODEL_QUALITY_BASE and all(item == "A\t"+path
                    or re.fullmatch(r"[AM]\tbackend/migrations/[a-zA-Z0-9_]+_test\.go", item)
                    for item in changed.splitlines()), "降智检测专项仅覆盖v0.1.255到固定246迁移")
            if special[0] == UPSTREAM216_PROFILE:
                reviewed_upstream216_schema(base, sha, changed, git)
            if special[0] == "platform-guarded-242-v1":
                reviewed_platform242_schemas(base, sha, changed, git)
        else:
            contract = additive_column(content)
        if approvals is None:
            approvals = json.loads(git("show", sha+":"+APPROVALS_PATH))
            require(approvals.get("version") == 1 and isinstance(approvals.get("approvals"), list), "兼容审批格式无效")
        matches = [entry for entry in approvals["approvals"] if entry.get("compatible_from") == base and entry.get("path") == path]
        require(len(matches) == 1, "新增字段缺少针对当前旧版本的唯一兼容审批")
        approval = matches[0]
        require(approval.get("checksum") == checksum(content), "迁移内容与兼容审批摘要不符")
        if special:
            require(approval.get("profile") == special[0] and "column" not in approval, "专项迁移与兼容审批不符")
            if special[0] == IMAGE248_PROFILE:
                require(approval.get("schema_change") == IMAGE248_SCHEMA, "248审批缺少固定分组Ent差异")
            if special[0] == UPSTREAM216_PROFILE:
                require(approval.get("schema_change") == UPSTREAM216_SCHEMA, "0.2.16审批缺少固定分组Ent差异")
            if special[0] == "platform-guarded-241-v1":
                require(approval.get("schema_change") == PLATFORM_SCHEMA, "241平台审批缺少固定Ent差异")
                reviewed_platform_schema(base, sha, changed, git)
            if special[0] == "platform-guarded-242-v1":
                require(approval.get("schema_changes") == PLATFORM242_SCHEMAS, "242平台审批缺少两处固定Ent差异")
        else:
            require(approval.get("column") == contract and "profile" not in approval, "新增字段与兼容审批不符")
        contracts = approval.get("legacy_contracts", [])
        require(isinstance(contracts, list) and contracts, "缺少旧版读写契约审查")
        if special and special[0] == IMAGE258_PROFILE:
            require(len(contracts) == len(IMAGE258_LEGACY_PATHS) and
                    {item.get("path") for item in contracts} == IMAGE258_LEGACY_PATHS,
                    "258旧版尺寸解析、计价和用量入库契约不完整")
        if special and special[0] == IMAGE257_PROFILE:
            require(approval.get("schema_change") == IMAGE257_SCHEMA, "257 审批缺少固定分组 Ent 差异")
            require(len(contracts) == len(IMAGE257_LEGACY_PATHS) and
                    {item.get("path") for item in contracts} == IMAGE257_LEGACY_PATHS,
                    "257 旧分组读写、计费和鉴权快照契约不完整")
        if special and special[0] == RESELLER255_PROFILE:
            require(len(contracts) == len(RESELLER255_LEGACY_PATHS) and
                    {item.get("path") for item in contracts} == RESELLER255_LEGACY_PATHS,
                    "255 旧计价、消费和配置契约不完整")
        if special and special[0] == RESELLER254_PROFILE:
            require(len(contracts) == len(RESELLER254_LEGACY_PATHS) and
                    {item.get("path") for item in contracts} == RESELLER254_LEGACY_PATHS,
                    "254 旧用户、分组和计费契约不完整")
        if special and special[0] == MONITOR243_PROFILE:
            require(approval.get("schema_changes") == MONITOR243_SCHEMAS, "243审批缺少两处固定监控Ent差异")
            require(len(contracts) == len(MONITOR243_LEGACY_PATHS) and
                    {item.get("path") for item in contracts} == MONITOR243_LEGACY_PATHS, "243旧监控读写、探测及模板契约不完整")
        if special and special[0] == ULTRAFAST252_PROFILE:
            require(len(contracts) == len(ULTRAFAST252_LEGACY_PATHS) and
                    {item.get("path") for item in contracts} == ULTRAFAST252_LEGACY_PATHS,
                    "252旧渠道定价、批量替换及管理接口契约不完整")
        if special and special[0] == ROLLUP251_PROFILE:
            require(approval.get("schema_change") == ROLLUP251_SCHEMA, "251/252审批缺少固定分组Ent差异")
            require(len(contracts) == len(ROLLUP251_LEGACY_PATHS) and
                    {item.get("path") for item in contracts} == ROLLUP251_LEGACY_PATHS,
                    "251/252旧分组、汇总、清理和用量读写契约不完整")
        if special and special[0] == CACHE250_PROFILE:
            require(approval.get("schema_change") == CACHE250_SCHEMA, "249/250审批缺少固定用量Ent差异")
            require(len(contracts) == len(CACHE250_LEGACY_PATHS) and
                    {item.get("path") for item in contracts} == CACHE250_LEGACY_PATHS, "249/250旧用量及定价读写契约不完整")
        for legacy_contract in contracts:
            source = legacy_contract.get("path", "")
            require(re.fullmatch(r"backend/[a-zA-Z0-9_/]+\.go", source) is not None and not source.endswith("_test.go"), "旧版契约路径无效")
            require(checksum(git("show", base+":"+source)) == legacy_contract.get("checksum"), "旧版读写实现与审批摘要不符")
        policy["migrations"].append({"filename": filename, "checksum": checksum(content), **contract})
    if policy["migrations"]:
        result["migration_class"] = "expand"
    return result


LOCAL_CHECKS = {"backend", "database", "race", "frontend", "bluegreen"}

# 已审查的 v1 写入协议。按 Git blob 核对两端源码，避免两个同样改变过的版本被误认成 v1。
INFLIGHT_V1 = {
    "backend/internal/repository/billing_inflight.lua": "74f78308f09c0abffd31c97a4934d8e21ae80622",
    "backend/internal/repository/billing_inflight_cache.go": "f794961d95bf5f66df74a49603540dec83b9df23",
    "backend/internal/service/billing_inflight_reservation.go": "45fdfca2efe20d8a130107fa5750b521b9387401",
}


def inflight_evidence(base, sha, image, git):
    for commit in (base, sha):
        tree = git("ls-tree", commit, "--", *INFLIGHT_V1)
        expected = {f"100644 blob {blob}\t{path}" for path, blob in INFLIGHT_V1.items()}
        if set(tree.splitlines()) != expected:
            return {}
        # 额外直接写入明细的路径必须重新审查，不能仅凭生命周期能力声明放行。
        writers = git("grep", "-l", "-E", r"billing:inflight|billingInflight(Keys|ScopeKeys|Script|Lua|AccountingKey)|\.inflightOperation\(",
                      commit, "--", "backend", ":!**/*_test.go", ":!**/dist/**")
        if writers != commit + ":backend/internal/repository/billing_inflight_cache.go":
            return {}
    return {"inflight_protocol": {"name": "billing_inflight_aggregate_v1", "base": base, "sha": sha, "image": image}}


def checked_local_report(report, sha):
    require(report.get("sha") == sha and report.get("version") == 1, "本地验收提交不一致")
    checks = report.get("checks", {})
    require(set(checks) == LOCAL_CHECKS, "本地验收项目不完整")
    for name, item in checks.items():
        require(item.get("exit_code") == 0 and item.get("command") and
                re.fullmatch(r"[a-f0-9]{64}", item.get("log_sha256", "")), "本地验收未通过："+name)
    return checks

def local_evidence(args):
    require(re.fullmatch(r"[a-f0-9]{40}", args.sha), "提交无效")
    require(re.fullmatch(r"sha256:[a-f0-9]{64}", args.image), "本地发布需要不可变镜像ID")
    require(args.local_report, "缺少本地验收报告")
    def git(*arguments):
        return subprocess.check_output(["git", *arguments], text=True, encoding="utf-8").strip()
    require(git("rev-parse", "HEAD") == args.sha and not git("status", "--porcelain"), "本地发布必须使用干净的固定提交")
    path = Path(args.local_report).resolve()
    report = json.loads(path.read_text(encoding="utf-8"))
    checks = checked_local_report(report, args.sha)
    for name, item in checks.items():
        log = (path.parent/item.get("log", "")).resolve()
        require(log.parent == path.parent and log.is_file(), "验收日志路径无效")
        require(hashlib.sha256(log.read_bytes()).hexdigest() == item["log_sha256"], "验收日志摘要不一致："+name)
    state = json.loads(Path(args.state).read_text(encoding="utf-8"))
    require(state.get("schema") == 1 and state.get("active") in ("blue", "green"), "活动实例基线无效")
    base = state["slots"][state["active"]]["sha"]
    prior = state.get("release", {})
    if prior.get("sha") == args.sha and prior.get("image") == args.image:
        base = prior["compatible_from"]
    release = {"validation_mode":"local", "sha":args.sha, "image":args.image,
               "local_validation":{"version":1,"sha":args.sha,"checks":checks},
               "ci":"not_run", "security":"not_run", **migration_evidence(base,args.sha,git),
               **inflight_evidence(base, args.sha, args.image, git)}
    Path(args.output).write_text(json.dumps(release,ensure_ascii=False,indent=2)+"\n",encoding="utf-8")
    print("已绑定本地验收、固定提交、不可变镜像ID和迁移证据；CI未运行")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--mode", choices=("ci", "local"), default="ci")
    parser.add_argument("--local-report")
    parser.add_argument("--repository")
    parser.add_argument("--sha", required=True)
    parser.add_argument("--image", required=True)
    parser.add_argument("--state", required=True)
    parser.add_argument("--output", required=True)
    args = parser.parse_args()
    if args.mode == "local":
        local_evidence(args)
        return
    require(args.repository and re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", args.repository), "仓库名无效")
    require(re.fullmatch(r"[a-f0-9]{40}", args.sha), "提交无效")
    require(re.fullmatch(r"[A-Za-z0-9._/:-]+@sha256:[a-f0-9]{64}", args.image), "需要固定镜像摘要")
    token = os.environ.get("GITHUB_TOKEN", "")
    require(token, "缺少只读 Actions API 令牌")
    api = "https://api.github.com/repos/"+args.repository

    def get(path):
        req = urllib.request.Request(api+path, headers={"Authorization": "Bearer "+token, "Accept": "application/vnd.github+json", "X-GitHub-Api-Version": "2022-11-28"})
        with urllib.request.urlopen(req, timeout=30) as response:
            return json.load(response)

    def git(*arguments):
        return subprocess.check_output(["git", *arguments], text=True).strip()

    require(git("rev-parse", "HEAD") == args.sha, "执行器代码不是候选提交")
    checks = {}
    for workflow, required in REQUIRED.items():
        runs = get("/actions/workflows/"+workflow+"/runs?"+urllib.parse.urlencode({"head_sha": args.sha, "event": "push", "per_page": 100}))["workflow_runs"]
        checks[workflow] = checked_run(runs, args.sha, required, lambda run: get(f'/actions/runs/{run["id"]}/attempts/{run.get("run_attempt", 1)}/jobs?per_page=100')["jobs"])
    state = json.loads(Path(args.state).read_text())
    require(state.get("schema") == 1 and state.get("active") in ("blue", "green"), "活动实例基线无效")
    base = state["slots"][state["active"]]["sha"]
    # SSH 重试必须复用同一份记录；已经切流时沿用该发布的原始兼容基线。
    prior = state.get("release", {})
    if prior.get("sha") == args.sha and prior.get("image") == args.image:
        base = prior["compatible_from"]
    result = {"sha": args.sha, "image": args.image, "ci_sha": args.sha, "ci": "success", "security": "success", "checks": checks,
              **migration_evidence(base, args.sha, git), **inflight_evidence(base, args.sha, args.image, git)}
    path = Path(args.output)
    path.write_text(json.dumps(result, ensure_ascii=False, indent=2)+"\n")
    path.chmod(0o600)
    print("已绑定固定提交、镜像摘要、完整门禁及迁移兼容证据："+result["migration_class"])


if __name__ == "__main__":
    main()
