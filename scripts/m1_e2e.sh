#!/usr/bin/env bash
# M1 端到端验收：用真实的 rwad 和 rwa 走一遍完整流程。
#
#   生成密钥 -> 创世 -> 启动节点 -> 登记 -> 转账 -> 查询回执
#   -> 状态证明（存在、不存在、被改动）-> 停止 -> 从创世重放 -> 重启核对
#
# 所有数据写在临时目录里，结束后自动删除。用到的口令是临时生成的，
# 只保护这次测试里的一次性密钥。
#
# 环境变量：
#   RWA_E2E_PORT   节点 RPC 端口，默认 18545
#   RWA_E2E_KEEP   设为 1 时保留临时目录，便于排查

set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

PORT="${RWA_E2E_PORT:-18545}"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/rwa-m1-e2e.XXXXXX")"
NODE_HOME="$WORK/node"
NODE_PID=""
STEP=0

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
}
trap cleanup EXIT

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

# ---------------------------------------------------------------------------

step "编译"
go build -o bin/ ./cmd/...
ok "bin/rwad、bin/rwa、bin/rwabench"

step "生成四个账户"
ALICE="$(rwa --json keys new alice | field address)"
BOB="$(rwa --json keys new bob | field address)"
CAROL="$(rwa --json keys new carol | field address)"
VALIDATOR="$(rwa --json keys new validator | field address)"
[[ ${#ALICE} -eq 96 && ${#BOB} -eq 96 && ${#CAROL} -eq 96 && ${#VALIDATOR} -eq 96 ]] || fail "地址长度不是 48 字节"
ok "地址均为 48 字节（96 个十六进制字符）"

step "生成创世并启动节点"
rwad init --home "$NODE_HOME" --chain-id rwa-lab-1 --operator "$VALIDATOR" \
  --alloc "$ALICE:1000rwc" --block-interval-ms 500 >/dev/null
start_node
[[ "$(rwa --json status | field chain_id)" == "rwa-lab-1" ]] || fail "链 ID 不对"
ok "节点已出块，链 ID 为 rwa-lab-1"

step "alice 登记公钥（双签）"
[[ "$(rwa --json account alice | field registered)" == "false" ]] || fail "创世时 alice 不应已登记"
REG="$(rwa --json register --from alice --wait)"
REG_FEE="$(echo "$REG" | field fee)"
[[ "$(echo "$REG" | field status)" == "confirmed" ]] || fail "登记交易未确认"
ACC="$(rwa --json account alice)"
[[ "$(echo "$ACC" | field registered)" == "true" ]] || fail "登记后状态仍为未登记"
[[ "$(echo "$ACC" | field nonce)" == "1" ]] || fail "登记后 Nonce 应为 1"
ok "登记交易 $(echo "$REG" | field size) 字节，手续费 $REG_FEE"

step "alice 向 bob 转 25 RWC（单签）"
PAY="$(rwa --json pay --from alice --to bob --amount 25rwc --wait)"
PAY_FEE="$(echo "$PAY" | field fee)"
PAY_TXID="$(echo "$PAY" | field txid)"
[[ "$(echo "$PAY" | field status)" == "confirmed" ]] || fail "转账交易未确认"
BOB_BAL="$(rwa --json account bob | field balance)"
ALICE_BAL="$(rwa --json account alice | field balance)"
[[ "$BOB_BAL" == "25000000" ]] || fail "bob 余额为 $BOB_BAL，应为 25000000"
WANT=$((1000000000 - 25000000 - REG_FEE - PAY_FEE))
[[ "$ALICE_BAL" == "$WANT" ]] || fail "alice 余额为 $ALICE_BAL，应为 $WANT"
ok "转账交易 $(echo "$PAY" | field size) 字节，手续费 $PAY_FEE；两边余额与手续费逐单位吻合"

step "查询回执"
TX="$(rwa --json tx "$PAY_TXID")"
[[ "$(echo "$TX" | field status)" == "confirmed" ]] || fail "回执状态不是已确认"
PAY_HEIGHT="$(echo "$TX" | field height)"
rwa --json block "$PAY_HEIGHT" | grep -q "$PAY_TXID" || fail "区块 $PAY_HEIGHT 里找不到这笔交易"
ok "交易在高度 $PAY_HEIGHT，区块的交易列表里有它"

step "无效操作被节点拒绝"
if rwa pay --from bob --to alice --amount 1rwc >"$WORK/out.txt" 2>&1; then fail "未登记的账户转账成功了"; fi
grep -q "尚未登记" "$WORK/out.txt" || fail "拒绝原因不是未登记：$(cat "$WORK/out.txt")"
if rwa pay --from alice --to bob --amount 5000rwc >"$WORK/out.txt" 2>&1; then fail "超出余额的转账成功了"; fi
grep -q "余额不足" "$WORK/out.txt" || fail "拒绝原因不是余额不足：$(cat "$WORK/out.txt")"
if rwa register --from alice >"$WORK/out.txt" 2>&1; then fail "重复登记成功了"; fi
[[ "$(rwa --json account bob | field balance)" == "25000000" ]] || fail "被拒绝的操作改变了余额"
ok "未登记账户转账、超额转账、重复登记均被拒绝，余额不变"

step "状态证明：存在的账户"
rwa proof get bob --out "$WORK/bob.proof.json" >/dev/null
rwa proof verify --file "$WORK/bob.proof.json" >"$WORK/out.txt" || fail "bob 的证明未通过"
grep -q "25 RWC" "$WORK/out.txt" || fail "证明里的余额不对"
PROOF_HEIGHT="$(field height <"$WORK/bob.proof.json")"
ROOT_AT="$(rwa --json block "$PROOF_HEIGHT" | field state_root)"
rwa proof verify --file "$WORK/bob.proof.json" --root "$ROOT_AT" >/dev/null || fail "用 --root 校验未通过"
ok "高度 $PROOF_HEIGHT 的证明通过，余额 25 RWC"

step "状态证明：不存在的账户"
rwa proof get carol --out "$WORK/carol.proof.json" >/dev/null
rwa proof verify --file "$WORK/carol.proof.json" >"$WORK/out.txt" || fail "carol 的不存在证明未通过"
grep -q "不存在" "$WORK/out.txt" || fail "结论不是不存在"
ok "从未收过款的地址得到不存在证明并通过"

step "状态证明：被改动后必须失败"
VALUE="$(field value <"$WORK/bob.proof.json")"
sed "s/$VALUE/$(flip_last "$VALUE")/" "$WORK/bob.proof.json" >"$WORK/bad1.json"
if rwa proof verify --file "$WORK/bad1.json" >/dev/null 2>&1; then fail "改动账户记录后证明仍通过"; fi
SIB="$(grep -A1 '"siblings"' "$WORK/bob.proof.json" | tail -1 | tr -d ' ",')"
[[ ${#SIB} -eq 96 ]] || fail "证明里没有兄弟节点，无法做改动测试"
sed "s/$SIB/$(flip_last "$SIB")/" "$WORK/bob.proof.json" >"$WORK/bad2.json"
if rwa proof verify --file "$WORK/bad2.json" >/dev/null 2>&1; then fail "改动兄弟节点后证明仍通过"; fi
sed "s/$BOB/$CAROL/" "$WORK/bob.proof.json" >"$WORK/bad3.json"
if rwa proof verify --file "$WORK/bad3.json" >/dev/null 2>&1; then fail "把证明换到另一个地址后仍通过"; fi
if rwa proof verify --file "$WORK/bob.proof.json" --root "$(flip_last "$ROOT_AT")" >/dev/null 2>&1; then fail "状态根不符时仍通过"; fi
ok "改动账户记录、兄弟节点、地址或状态根，校验都失败"

step "停止节点，从创世重放"
BEFORE="$(rwa --json status)"
stop_node
rwad replay --home "$NODE_HOME" --out "$WORK/replay" >"$WORK/out.txt" || fail "重放失败：$(cat "$WORK/out.txt")"
grep -q "均与源链一致" "$WORK/out.txt" || fail "重放没有给出一致性结论"
ok "$(head -1 "$WORK/out.txt" | sed 's/  */ /g')"

step "重启节点，核对链头和余额"
start_node
BEFORE_HEIGHT="$(echo "$BEFORE" | field height)"
[[ "$(rwa --json status | field height)" -ge "$BEFORE_HEIGHT" ]] || fail "重启后高度回退了"
[[ "$(rwa --json block "$BEFORE_HEIGHT" | field id)" == "$(echo "$BEFORE" | field block_id)" ]] || fail "重启后原链头区块变了"
# 节点重启后应当继续出块。
AFTER_HEIGHT="$BEFORE_HEIGHT"
for _ in $(seq 1 50); do
  AFTER_HEIGHT="$(rwa --json status | field height)"
  [[ "$AFTER_HEIGHT" -gt "$BEFORE_HEIGHT" ]] && break
  sleep 0.1
done
[[ "$AFTER_HEIGHT" -gt "$BEFORE_HEIGHT" ]] || fail "重启后 5 秒内没有出新块"
[[ "$(rwa --json account bob | field balance)" == "25000000" ]] || fail "重启后 bob 余额变了"
[[ "$(rwa --json tx "$PAY_TXID" | field status)" == "confirmed" ]] || fail "重启后查不到已确认的交易"
rwa proof verify --file "$WORK/bob.proof.json" >/dev/null || fail "重启后旧高度的证明不再通过"
stop_node
ok "原链头不变，重启后继续出块到高度 $AFTER_HEIGHT；余额、回执和旧高度的证明都还在"

printf '\nM1 端到端验收全部通过（%d 步）。\n' "$STEP"
