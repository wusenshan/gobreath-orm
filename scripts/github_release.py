#!/usr/bin/env python3
"""把 CHANGELOG 的版本节同步成 GitHub Release。

为什么需要它：仓库有 17 个 tag，但 GitHub 上 0 个 Release。Releases 是别人在
「仓库首页 / 关注者通知 / pkg.go.dev 的版本页」看到版本内容的地方；只有 tag 的话，
外面看起来像「从没发过版」。这个脚本让「发版」这件事不再靠手动点网页。

用法（只需 Python 3 标准库，无需 pip）：

    export GITHUB_TOKEN=ghp_xxx          # 需要 repo/public_repo 权限
    python scripts/github_release.py --dry-run   # 先看会做什么
    python scripts/github_release.py             # 真的建

默认读 CHANGELOG.en.md（GitHub 面向国际读者），可用 --changelog 指定。
已存在 Release 的 tag 会跳过，可反复执行。
"""

from __future__ import annotations

import argparse
import json
import os
import re
import subprocess
import sys
import urllib.error
import urllib.request

API = "https://api.github.com"
SECTION_RE = re.compile(r"^##\s+v?(\d+\.\d+\.\d+)\b(.*)$")


def repo_slug() -> str:
    url = subprocess.check_output(["git", "config", "--get", "remote.origin.url"], text=True).strip()
    m = re.search(r"github\.com[:/]([^/]+)/(.+?)(?:\.git)?$", url)
    if not m:
        sys.exit(f"无法从 remote.origin.url 解析 owner/repo：{url}")
    return f"{m.group(1)}/{m.group(2)}"


def local_tags() -> list[str]:
    out = subprocess.check_output(["git", "tag", "--sort=-v:refname"], text=True)
    return [t.strip() for t in out.splitlines() if t.strip()]


def parse_changelog(path: str) -> dict[str, tuple[str, str]]:
    """版本 → (标题行, 正文)。只取 `## vX.Y.Z` 开头的节。"""
    sections: dict[str, tuple[str, str]] = {}
    current: str | None = None
    heading = ""
    buf: list[str] = []

    def flush() -> None:
        if current:
            sections[current] = (heading, "\n".join(buf).strip())

    with open(path, encoding="utf-8") as f:
        for line in f:
            m = SECTION_RE.match(line.rstrip("\n"))
            if m:
                flush()
                current, heading = m.group(1), line.strip()
                buf = []
            elif line.startswith("## "):
                flush()
                current, heading, buf = None, "", []
            elif current:
                buf.append(line.rstrip("\n"))
    flush()
    return sections


def api(method: str, path: str, token: str, payload: dict | None = None):
    data = json.dumps(payload).encode() if payload else None
    req = urllib.request.Request(
        API + path,
        data=data,
        method=method,
        headers={
            "Authorization": f"Bearer {token}",
            "Accept": "application/vnd.github+json",
            "X-GitHub-Api-Version": "2022-11-28",
            "User-Agent": "gobreath-orm-release-sync",
            **({"Content-Type": "application/json"} if data else {}),
        },
    )
    with urllib.request.urlopen(req) as resp:
        return json.loads(resp.read().decode() or "{}")


def existing_releases(slug: str, token: str) -> set[str]:
    tags: set[str] = set()
    page = 1
    while True:
        batch = api("GET", f"/repos/{slug}/releases?per_page=100&page={page}", token)
        if not batch:
            return tags
        tags.update(r["tag_name"] for r in batch)
        page += 1


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--changelog", default="CHANGELOG.en.md")
    ap.add_argument("--dry-run", action="store_true")
    ap.add_argument("--token-env", default="GITHUB_TOKEN")
    args = ap.parse_args()

    token = os.environ.get(args.token_env, "")
    if not token and not args.dry_run:
        sys.exit(f"缺少 {args.token_env} 环境变量（dry-run 可不需要）。")

    slug = repo_slug()
    sections = parse_changelog(args.changelog)
    tags = local_tags()
    missing = [t for t in tags if t.lstrip("v") not in sections]
    if missing:
        print(f"⚠️  这些 tag 在 {args.changelog} 里找不到对应章节，将用占位正文：{', '.join(missing)}")

    done = set() if args.dry_run else existing_releases(slug, token)
    todo = [t for t in tags if t not in done]
    if not todo:
        print("所有 tag 都已有 Release，无需操作。")
        return 0

    print(f"仓库 {slug}：{len(tags)} 个 tag，待创建 {len(todo)} 个 Release")
    for tag in todo:
        ver = tag.lstrip("v")
        heading, body = sections.get(ver, (tag, f"Release {tag}."))
        payload = {
            "tag_name": tag,
            "name": heading.lstrip("# ").strip() or tag,
            "body": body or f"Release {tag}.",
            "draft": False,
            "prerelease": False,
        }
        if args.dry_run:
            first = (body.splitlines() or [""])[0][:70]
            print(f"  [dry-run] {tag}  name={payload['name']!r}  body={len(body)} 字符  首行={first!r}")
            continue
        try:
            rel = api("POST", f"/repos/{slug}/releases", token, payload)
            print(f"  ✅ {tag} → {rel.get('html_url')}")
        except urllib.error.HTTPError as e:
            detail = e.read().decode(errors="replace")[:300]
            print(f"  ❌ {tag} 失败 {e.code}: {detail}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
