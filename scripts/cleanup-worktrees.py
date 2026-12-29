#!/usr/bin/env python3
"""清理本仓库相邻的历史工作树；默认只预览，不删除分支或审计副本。"""
import argparse
import datetime
from pathlib import Path
import subprocess


ROOT = Path(__file__).resolve().parents[1]
WORKTREES = ROOT.with_name(ROOT.name + "-wt")
AUDIT = ROOT.with_name(ROOT.name + "-antigravity-audit")


def git(repo, *args, check=True):
    return subprocess.run(
        ["git", "-C", str(repo), *args], check=check, capture_output=True
    )


def records(repo):
    entries = git(repo, "worktree", "list", "--porcelain", "-z").stdout
    result = []
    for entry in entries.split(b"\0\0"):
        fields = {}
        for line in entry.split(b"\0"):
            key, _, value = line.partition(b" ")
            if key:
                fields[key.decode()] = value.decode(errors="surrogateescape")
        if "worktree" in fields:
            result.append(fields)
    return result


def paths(repo, *args):
    return [Path(p.decode(errors="surrogateescape")) for p in
            git(repo, "ls-files", "-z", *args).stdout.split(b"\0") if p]


def reason(entry):
    path = Path(entry["worktree"])
    if path.is_symlink() or path.resolve() != path or "locked" in entry or "prunable" in entry:
        return "跳过：路径异常、已锁定或待人工检查", False, False
    head = entry["HEAD"]
    if git(ROOT, "merge-base", "--is-ancestor", head, "HEAD", check=False).returncode:
        # 仅允许仍有分支引用的、全部补丁已合入的工作树。
        if "branch" not in entry:
            return "跳过：未合并 detached HEAD", False, False
        cherry = git(ROOT, "cherry", "HEAD", head).stdout.decode().splitlines()
        if not cherry or any(not line.startswith("- ") for line in cherry):
            return "跳过：存在未合入的提交", False, False
    if (git(path, "diff", "--quiet", "--", check=False).returncode
            or git(path, "diff", "--cached", "--quiet", "--", check=False).returncode):
        return "跳过：有已跟踪变更", False, False
    if paths(path, "--others", "--ignored", "--exclude-standard"):
        return "跳过：存在被忽略的本地文件", False, False
    untracked = paths(path, "--others", "--exclude-standard")
    if untracked:
        # 只识别此次已独立核对的历史 QA 证据；其他文件一律保留。
        if path.name != "qa-07375dd":
            return "跳过：存在未跟踪文件", False, False
        origin = Path("docs/reports/phase-14/evidence/07375dd")
        archive = Path("docs/reports/phase-14/evidence/3497bad/history-07375dd")
        for item in untracked:
            if not item.is_relative_to(origin):
                return "跳过：发现其他未跟踪文件", False, False
            old = path / item
            relative = archive / item.relative_to(origin)
            new = ROOT / relative
            if (old.is_symlink() or new.is_symlink() or not old.is_file()
                    or not new.is_file() or old.read_bytes() != new.read_bytes()
                    or git(ROOT, "diff", "--quiet", "HEAD", "--", str(relative), check=False).returncode
                    or git(ROOT, "ls-files", "--error-unmatch", str(relative), check=False).returncode):
                return "跳过：QA 证据未完整归档", False, False
        return f"可清理：{len(untracked)} 份证据已合入且逐字节一致", True, True
    return "可清理：工作树干净且提交已合入或补丁等价", True, False


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--apply", action="store_true", help="实际执行（须先关闭使用这些工作树的 Agent/终端）")
    args = parser.parse_args()
    if (WORKTREES.is_symlink() or AUDIT.is_symlink()
            or (ROOT.parent / ".mssh-cleanup-archive").is_symlink()):
        parser.error("发现同级目录为符号链接，停止")
    if git(ROOT, "rev-parse", "--show-toplevel").stdout.decode().strip() != str(ROOT):
        parser.error("主仓库路径未匹配")
    count = 0
    for entry in records(ROOT):
        path = Path(entry["worktree"])
        if path.parent != WORKTREES:
            continue
        message, safe, force = reason(entry)
        print(f"{path.name}: {message}", flush=True)
        if safe:
            count += 1
            if args.apply:
                # Git 自己维护注册元数据；保留全部分支，不使用 rm -rf。
                command = ["worktree", "remove"] + (["--force"] if force else []) + [str(path)]
                git(ROOT, *command)
    if args.apply and WORKTREES.is_dir() and not any(WORKTREES.iterdir()):
        WORKTREES.rmdir()
    if AUDIT.exists():
        if not (AUDIT / ".git").is_dir() or len(records(AUDIT)) != 1:
            print("审计副本：跳过（非独立仓库或有其他工作树）")
        else:
            stamp = datetime.datetime.now().strftime("%Y%m%d-%H%M%S-%f")
            destination = ROOT.parent / ".mssh-cleanup-archive" / stamp / AUDIT.name
            print(f"审计副本：完整归档移动到 {destination}（保留 .git 与所有报告）")
            if args.apply:
                destination.parent.mkdir(parents=True, exist_ok=False)
                AUDIT.rename(destination)
    print(f"{'已清理' if args.apply else '预计可清理'} {count} 个工作树；不删除 Git 分支。")


if __name__ == "__main__":
    main()
