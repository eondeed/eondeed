#!/usr/bin/env bash
# 把钱包后台 rwa 编出来，放到 Tauri 找随包程序的地方。
# Tauri 要求文件名带目标三元组：binaries/rwa-aarch64-apple-darwin。
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo="$(cd "$here/../../../.." && pwd)"
triple="$(rustc -vV | sed -n 's/^host: //p')"
if [ -z "$triple" ]; then
  echo "读不到 Rust 的目标三元组，先装好 rustc" >&2
  exit 1
fi

out="$here/../src-tauri/binaries/rwa-$triple"
mkdir -p "$(dirname "$out")"
(cd "$repo" && go build -trimpath -ldflags "-s -w" -o "$out" ./cmd/rwa)
echo "钱包后台已生成：$out"
