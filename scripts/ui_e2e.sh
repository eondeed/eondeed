#!/usr/bin/env bash
# 图形界面的端到端验收：用真实的 rwad 起一条链，让钱包后台（rwa serve --stdio，
# 图形钱包用的就是它）走一遍答辩主线，再核对区块浏览器后端 rwascan 的接口。
#
#   命令行建账户、创世，启动节点和 rwascan
#   -> 钱包后台解锁命令行建的账户（两边共用一套密钥库），四个账户登记公钥
#   -> 后台新建一个账户，收款后登记
#   -> 签发留证 365 天和 3,650 天的两张仓单：前者单签，后者双签
#   -> 双签仓单省略 SLH-DSA 转让被节点拒绝，补上后成功
#   -> 核销、核验资料、追加授权、审计、状态证明
#   -> 每一笔都和命令行钱包 rwa --json 的输出对照
#   -> rwascan 的摘要、交易、仓单、地址、搜索接口和链上一致
#
# 需要 python3（只用标准库）。所有数据写在临时目录里，结束后自动删除。
# 环境变量见 e2e_lib.sh。这里节点的默认端口是 28545，rwascan 用它加 100，
# 避开四节点测试网和实验脚本占用的 18545 到 18548。另外：
#   RWA_E2E_HOLD    通过之后让节点和 rwascan 再运行这么多秒，便于打开浏览器页面
#                   对着这条链看
#   RWA_E2E_STATIC  浏览器前端打包结果所在的目录，默认 web/apps/explorer/dist；
#                   目录里有 index.html 时 rwascan 会一并提供页面

export RWA_E2E_PORT="${RWA_E2E_PORT:-28545}"
E2E_NAME=ui-e2e
# shellcheck source=scripts/e2e_lib.sh
source "$(dirname "$0")/e2e_lib.sh"

SCAN_PORT=$((PORT + 100))
SCAN_PID=""
stop_scan() {
  if [[ -n "$SCAN_PID" ]] && kill -0 "$SCAN_PID" 2>/dev/null; then
    kill "$SCAN_PID" 2>/dev/null || true
    wait "$SCAN_PID" 2>/dev/null || true
  fi
}
trap 'stop_scan; cleanup' EXIT

command -v python3 >/dev/null || fail "找不到 python3"

# ---------------------------------------------------------------------------

step "编译"
go build -o bin/ ./cmd/...
ok "bin/rwad、bin/rwa、bin/rwascan"

step "命令行建账户、创世并启动节点"
for name in warehouse alice bob auditor validator; do
  rwa keys new "$name" >/dev/null
done
addr() { rwa --json keys show "$1" | field address; }
rwad init --home "$NODE_HOME" --chain-id rwa-lab-1 --operator "$(addr validator)" \
  --alloc "$(addr warehouse):100rwc" --alloc "$(addr alice):100rwc" \
  --alloc "$(addr bob):100rwc" --alloc "$(addr auditor):100rwc" \
  --block-interval-ms 500 >/dev/null
start_node
ok "节点在 127.0.0.1:$PORT，发行人、持有人、受让人、审计方各有 100 RWC"

step "启动 rwascan"
STATIC_DIR="${RWA_E2E_STATIC:-$ROOT/web/apps/explorer/dist}"
STATIC=()
if [[ -f "$STATIC_DIR/index.html" ]]; then STATIC=(--static "$STATIC_DIR"); fi
"$ROOT/bin/rwascan" --rpc "http://127.0.0.1:$PORT" --listen "127.0.0.1:$SCAN_PORT" ${STATIC[@]+"${STATIC[@]}"} >>"$WORK/scan.log" 2>&1 &
SCAN_PID=$!
for _ in $(seq 1 100); do
  if curl -sf "http://127.0.0.1:$SCAN_PORT/api/v1/summary" >/dev/null 2>&1; then break; fi
  kill -0 "$SCAN_PID" 2>/dev/null || fail "rwascan 启动后立即退出：$(tail -5 "$WORK/scan.log")"
  sleep 0.1
done
curl -sf "http://127.0.0.1:$SCAN_PORT/api/v1/summary" >/dev/null || fail "rwascan 10 秒内没有就绪"
ok "rwascan 在 127.0.0.1:$SCAN_PORT"

# 之后的步骤由 ui_e2e.py 驱动钱包后台完成。口令经环境变量 RWA_PASSWORD 传过去，
# 不出现在命令行里。
# 退出码 3 表示各步都跑到了，但记下了不影响后续步骤的问题：链上的数据是齐的，
# 照样可以留着节点看页面，最后仍按失败退出。
rc=0
python3 "$ROOT/scripts/ui_e2e.py" \
  --rwa "$ROOT/bin/rwa" --scan "http://127.0.0.1:$SCAN_PORT" --work "$WORK" --first-step "$((STEP + 1))" \
  || rc=$?
if [[ "$rc" -ne 0 && "$rc" -ne 3 ]]; then
  fail "钱包后台或 rwascan 的验收没有通过（rwascan 的日志在 $WORK/scan.log）"
fi

if [[ "$rc" -eq 0 ]]; then
  printf '\n图形界面的后台全部通过。\n'
else
  printf '\n各步都跑到了，但上面列出的问题还没有解决。\n'
fi

if [[ "${RWA_E2E_HOLD:-0}" -gt 0 ]]; then
  printf '节点和 rwascan 再运行 %s 秒：http://127.0.0.1:%s\n' "$RWA_E2E_HOLD" "$SCAN_PORT"
  sleep "$RWA_E2E_HOLD"
fi

[[ "$rc" -eq 0 ]] || exit 1
