# 端到端验收脚本的公共部分，由 m1_e2e.sh、m2_e2e.sh 和 m3_e2e.sh 引用，不单独执行。
# eondeed/wallet 仓库的 scripts/ui_e2e.sh 也引用它，改接口时那边要跟着改。
#
# 引用前先设置 E2E_NAME（用于临时目录名）。引用后可以使用：
#   $ROOT $WORK $NODE_HOME $PORT，以及 step、ok、fail、field、rwa、rwad、
#   start_node、stop_node、flip_last。
#
# 所有数据写在临时目录里，结束后自动删除。用到的口令是临时生成的，
# 只保护这次测试里的一次性密钥。
#
# 脚本最后一行调用 passed。没有走到那里就退出的，退出码一律不是 0。
#
# 变量名后面紧跟中文或中文标点时写成 ${NAME}。macOS 自带的 bash 3.2 在
# C.UTF-8 这样的区域设置下会把后面的字节当成变量名的一部分，报“未绑定的变量”，
# 而且这样退出时退出码是 0。
#
# 环境变量：
#   RWA_E2E_PORT   节点 RPC 端口，默认 18545
#   RWA_E2E_KEEP   设为 1 时保留临时目录，便于排查

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

PORT="${RWA_E2E_PORT:-18545}"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/rwa-${E2E_NAME:-e2e}.XXXXXX")"
NODE_HOME="$WORK/node"
NODE_PID=""
STEP=0
E2E_DONE=0
E2E_RC=0

export RWA_HOME="$WORK/wallet"
export RWA_RPC="http://127.0.0.1:$PORT"
RWA_PASSWORD="$(openssl rand -hex 16)"
export RWA_PASSWORD

cleanup() {
  if [[ -n "$NODE_PID" ]] && kill -0 "$NODE_PID" 2>/dev/null; then
    kill "$NODE_PID" 2>/dev/null || true
    wait "$NODE_PID" 2>/dev/null || true
  fi
  if [[ "${RWA_E2E_KEEP:-0}" == "1" ]]; then
    echo "临时目录保留在 $WORK"
  else
    rm -rf "$WORK"
  fi
  # 只看退出码的自动化不能把半途退出当成通过。
  if [[ "$E2E_DONE" != "1" && "$E2E_RC" == "0" ]]; then
    printf '验收在第 %d 步半途退出，没有执行完，不算通过。\n' "$STEP" >&2
    E2E_RC=1
  fi
  exit "$E2E_RC"
}
trap 'E2E_RC=$?; cleanup' EXIT

# passed 在脚本的最后调用：打印成功标志。之后退出才算通过。
passed() { E2E_DONE=1; printf '\n%s 端到端验收全部通过（%d 步）。\n' "$1" "$STEP"; }

step() { STEP=$((STEP + 1)); printf '\n[%d] %s\n' "$STEP" "$1"; }
ok()   { printf '    通过：%s\n' "$1"; }
fail() { printf '    失败：%s\n' "$1" >&2; [[ -f "$WORK/node.log" ]] && tail -20 "$WORK/node.log" >&2; exit 1; }

# 从带缩进的 JSON 里取一个顶层字段的值。
field() { sed -n "s/^ *\"$1\": *\"\{0,1\}\([^\",]*\)\"\{0,1\},\{0,1\}\$/\1/p" | head -1; }

rwa()  { "$ROOT/bin/rwa" "$@"; }
rwad() { "$ROOT/bin/rwad" "$@"; }

start_node() {
  # 直接启动二进制，不经过上面的 shell 函数：经函数放到后台时 $! 是子 shell
  # 的进程号，kill 它并不会结束节点。
  "$ROOT/bin/rwad" start --home "$NODE_HOME" --rpc "127.0.0.1:$PORT" >>"$WORK/node.log" 2>&1 &
  NODE_PID=$!
  for _ in $(seq 1 100); do
    if rwa status >/dev/null 2>&1; then return 0; fi
    kill -0 "$NODE_PID" 2>/dev/null || fail "节点启动后立即退出"
    sleep 0.1
  done
  fail "节点 10 秒内没有就绪"
}

stop_node() {
  kill "$NODE_PID"
  wait "$NODE_PID" 2>/dev/null || true
  NODE_PID=""
}

# 把十六进制串的最后一位换成另一个值。
flip_last() {
  local s="$1" last="${1: -1}"
  if [[ "$last" == "0" ]]; then echo "${s%?}1"; else echo "${s%?}0"; fi
}

