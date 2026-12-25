#!/usr/bin/env bash
# 用真实的节点检验 TypeScript SDK（eondeed/sdk 仓库）：SDK 签名、发交易，命令行钱包来核对，再反过来。
#
#   scripts/sdk_e2e.sh [SDK 的安装包]
#
# 不给安装包时装 GitHub 上发布的那一版。要测本机的改动，在 SDK 仓库里运行 pnpm pack，
# 把得到的 .tgz 传进来。需要 node 22 以上。
#
# 所有数据写在临时目录里，结束后自动删除。环境变量 RWA_E2E_PORT 是节点的 RPC 端口，默认 28545。
set -euo pipefail

SDK_VERSION=0.1.0
sdk="https://github.com/eondeed/sdk/releases/download/v${SDK_VERSION}/eondeed-sdk-${SDK_VERSION}.tgz"
if [[ $# -gt 0 ]]; then sdk="$(cd "$(dirname "$1")" && pwd)/$(basename "$1")"; fi
cd "$(dirname "$0")/.."

work="$(mktemp -d "${TMPDIR:-/tmp}/rwa-sdk-e2e.XXXXXX")"
trap 'rm -rf "$work"' EXIT

echo "编译节点和命令行钱包"
go build -o bin/ ./cmd/rwad ./cmd/rwa
echo "安装 $sdk"
npm install --prefix "$work" --no-audit --no-fund --loglevel=error "$sdk"
cp scripts/sdk_e2e.mjs "$work/"
node "$work/sdk_e2e.mjs" "$PWD/bin"
