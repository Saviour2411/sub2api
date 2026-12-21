"""在线备份订单库、任务库与运行配置。扫描器独占库需另做停机备份。"""

import hashlib
import os
from contextlib import closing
from datetime import datetime, timedelta, timezone
from pathlib import Path
import shutil
import sqlite3
import time


# 扫描器使用 EXCLUSIVE 锁，不能在线读取或单拷数据库主文件。
DATABASES = ("epusdt.db", "epusdt-runtime.db")
CONFIGS = ("runtime/.env", "compose.yaml", "ops/pay.saviour.cc.cd.conf")
BEIJING = timezone(timedelta(hours=8))


def snapshot(source, target):
    deadline = time.monotonic() + 120

    def check_timeout(status, remaining, total):
        if time.monotonic() > deadline:
            raise TimeoutError(f"备份超时，保留未完成的目录供检查：{source.name}")

    with closing(sqlite3.connect(source.as_uri() + "?mode=ro", uri=True)) as src:
        with closing(sqlite3.connect(target)) as dst:
            src.backup(dst, pages=256, progress=check_timeout)
            # 仅修改副本的日志模式，恢复时不依赖在线文件的 WAL 和 SHM。
            dst.execute("PRAGMA journal_mode=DELETE")
            if dst.execute("PRAGMA quick_check").fetchall() != [("ok",)]:
                raise RuntimeError(f"副本完整性检查失败：{source.name}")
            if not dst.execute("SELECT 1 FROM sqlite_master WHERE type='table'").fetchone():
                raise RuntimeError(f"副本缺少业务表：{source.name}")


def main():
    os.umask(0o077)
    root = Path.cwd()
    backups = root / "backups"
    for directory in (root, backups, root / "ops", root / "runtime"):
        if directory.is_symlink() or not directory.is_dir() or directory.stat().st_mode & 0o077:
            raise RuntimeError(f"确认目录为独立私有目录后再备份：{directory}")
    databases = tuple("runtime/" + name for name in DATABASES)
    for name in databases + CONFIGS:
        path = root / name
        if path.is_symlink() or not path.is_file() or not path.stat().st_size:
            raise RuntimeError(f"源文件异常：{name}")

    stamp = datetime.now(BEIJING).strftime("online-%Y%m%d-%H%M%S-%f")
    work = backups / (stamp + ".partial")
    work.mkdir()
    (work / "runtime").mkdir()
    (work / "ops").mkdir()
    for name in databases:
        snapshot(root / name, work / name)
    for name in CONFIGS:
        shutil.copyfile(root / name, work / name)

    with (work / "SHA256SUMS").open("x", encoding="utf-8", newline="\n") as manifest:
        for name in databases + CONFIGS:
            with (work / name).open("rb") as stream:
                digest = hashlib.file_digest(stream, "sha256").hexdigest()
            manifest.write(f"{digest}  {name}\n")
    work.rename(backups / stamp)
    print(backups / stamp)


if __name__ == "__main__":
    main()
