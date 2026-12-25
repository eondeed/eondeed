#!/usr/bin/env bash
# M3 端到端验收：四个验证者各跑在一个容器里，用真实的 rwad 和 rwa 走一遍。
#
#   生成测试网 -> 启动四个容器 -> 核对四条链一致、每块带提交证书
#   -> 仓单业务分别提交给不同的节点 -> 交易广播到其余节点的交易池
#   -> 停掉一个验证者，换轮继续 -> 重启后追上
#   -> 2 对 2 分区，停止确认 -> 恢复后收敛 -> 强杀并重启，不双投 -> 从创世重放
#
# 需要 Docker 和 Docker Compose。测试网占用 10.77.0.0/24 网段和宿主机
# 127.0.0.1 上的四个连续端口。所有数据写在临时目录和临时卷里，结束后自动删除。
#
# 环境变量：
#   RWA_E2E_PORT   四个节点 RPC 的起始端口，默认 18545
#   RWA_E2E_KEEP   设为 1 时保留临时目录和容器，便于排查

E2E_NAME=m3-e2e
# shellcheck source=scripts/e2e_lib.sh
source "$(dirname "$0")/e2e_lib.sh"

NET="$WORK/net"
PROJECT=rwa-m3-e2e
IPS=(10.77.0.10 10.77.0.11 10.77.0.12 10.77.0.13)
NODES=(0 1 2 3)

dc() {
  RWA_TESTNET_DIR="$NET" \
  RWA_RPC_PORT0="$PORT" RWA_RPC_PORT1="$((PORT + 1))" RWA_RPC_PORT2="$((PORT + 2))" RWA_RPC_PORT3="$((PORT + 3))" \
    docker compose -p "$PROJECT" -f "$ROOT/deploy/docker-compose.yml" "$@"
}

m3_cleanup() {
  if [[ "${RWA_E2E_KEEP:-0}" == "1" ]]; then
    echo "容器保留，项目名 ${PROJECT}；清理命令：docker compose -p $PROJECT down -v"
  else
    dc down -v --remove-orphans >/dev/null 2>&1 || true
  fi
  cleanup
}
trap 'E2E_RC=$?; m3_cleanup' EXIT

fail() {
  printf '    失败：%s\n' "$1" >&2
  for i in "${NODES[@]}"; do
    echo "--- node$i 最后 12 行日志 ---" >&2
    dc logs --no-log-prefix --tail 12 "node$i" >&2 2>/dev/null || true
  done
  exit 1
}

# 向第 i 个节点发钱包命令。
rwa_n() { local i="$1"; shift; RWA_RPC="http://127.0.0.1:$((PORT + i))" "$ROOT/bin/rwa" "$@"; }
height() { rwa_n "$1" --json status 2>/dev/null | field height; }
block_id() { rwa_n "$1" --json block "$2" | field id; }
# 从 block 的 JSON 里数提交证书的签名者个数。
count_signers() { awk '/"signers"/{f=1; next} f && /\]/{exit} f{n++} END{print n + 0}'; }

max_height() {
  local m=0 h
  for i in "$@"; do h="$(height "$i")"; h="${h:-0}"; (( h > m )) && m="$h"; done
  echo "$m"
}

# wait_height <目标高度> <秒数> <节点...>：等这些节点都确认到目标高度。
wait_height() {
  local target="$1" limit="$2"; shift 2
  local deadline=$((SECONDS + limit)) h okay
  while true; do
    okay=1
    for i in "$@"; do h="$(height "$i")"; (( ${h:-0} >= target )) || okay=0; done
    (( okay )) && return 0
    (( SECONDS >= deadline )) && return 1
    sleep 0.3
  done
}

wait_rpc() {
  for _ in $(seq 1 150); do
    rwa_n "$1" status >/dev/null 2>&1 && return 0
    sleep 0.2
  done
  fail "node$1 的 RPC 30 秒内没有就绪"
}

# same_block <高度> <节点...>：这些节点在该高度的区块相同时输出区块 ID。
same_block() {
  local h="$1" ref="" id; shift
  for i in "$@"; do
    id="$(block_id "$i" "$h")"
    [[ -n "$id" ]] || fail "node$i 没有高度 $h 的区块"
    [[ -z "$ref" || "$id" == "$ref" ]] || fail "高度 ${h}：node$i 的区块 $id 与其他节点的 $ref 不同"
    ref="$id"
  done
  echo "$ref"
}

# ---------------------------------------------------------------------------

step "编译并构建节点镜像"
command -v docker >/dev/null || fail "找不到 docker 命令"
docker info >/dev/null 2>&1 || fail "Docker 没有运行"
go build -o bin/ ./cmd/...
ARCH="$(docker version --format '{{.Server.Arch}}')"
mkdir -p "$WORK/image"
CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -o "$WORK/image/rwad" ./cmd/rwad
cp deploy/Dockerfile "$WORK/image/"
docker build -q -t rwa-node:local "$WORK/image" >/dev/null || fail "镜像构建失败"
ok "镜像 rwa-node:local（linux/${ARCH}，不依赖 CGO）"

step "生成账户和四个验证者的测试网"
for name in warehouse alice bob val0 val1 val2 val3; do
  rwa keys new "$name" >/dev/null
done
addr() { rwa --json keys show "$1" | field address; }
WAREHOUSE="$(addr warehouse)"; ALICE="$(addr alice)"; BOB="$(addr bob)"
VALS=("$(addr val0)" "$(addr val1)" "$(addr val2)" "$(addr val3)")
rwad testnet --out "$NET" --chain-id rwa-lab-1 \
  --operators "${VALS[0]},${VALS[1]},${VALS[2]},${VALS[3]}" \
  --hosts "${IPS[0]},${IPS[1]},${IPS[2]},${IPS[3]}" \
  --alloc "$WAREHOUSE:100rwc" --alloc "$ALICE:100rwc" --alloc "$BOB:100rwc" \
  --block-interval-ms 1000 >"$WORK/testnet.txt" || fail "rwad testnet 失败"
for i in "${NODES[@]}"; do
  for f in genesis.json validator_key.json node_key.json config.json; do
    [[ -s "$NET/node$i/$f" ]] || fail "node$i 缺少 $f"
  done
  cmp -s "$NET/node0/genesis.json" "$NET/node$i/genesis.json" || fail "node$i 的创世文件与 node0 不同"
  [[ "$(grep -c '/p2p/' "$NET/node$i/config.json")" == "3" ]] || fail "node$i 的配置里应有 3 个对端节点"
done
[[ "$(cat "$NET"/node*/validator_key.json | grep '"seed"' | sort -u | wc -l | tr -d ' ')" == "4" ]] || fail "四个节点的共识密钥应各不相同"
ok "四个节点目录，创世文件相同，共识密钥和节点身份各不相同，互相列为对端"

step "启动四个容器"
dc up -d >"$WORK/compose.log" 2>&1 || fail "docker compose up 失败：$(tail -5 "$WORK/compose.log")"
for i in "${NODES[@]}"; do wait_rpc "$i"; done
wait_height 4 60 "${NODES[@]}" || fail "60 秒内四个节点没有都确认到高度 4"
for i in "${NODES[@]}"; do
  S="$(rwa_n "$i" --json status)"
  [[ "$(echo "$S" | field validators)" == "4" ]] || fail "node$i 看到的验证者个数不是 4"
  [[ "$(echo "$S" | field peers)" == "3" ]] || fail "node$i 连着的节点不是 3 个"
  [[ "$(rwa_n "$i" --json consensus | field validator)" == "${VALS[$i]}" ]] || fail "node$i 的验证者地址不对"
done
ok "四个节点互相连通，各自以自己的验证者身份参与共识，已确认到高度 $(max_height "${NODES[@]}")"

step "四条链一致，每个区块带着上一块的提交证书"
H="$(height 0)"
wait_height "$H" 30 "${NODES[@]}" || fail "节点之间的高度差没有收敛"
ID="$(same_block "$H" "${NODES[@]}")"
B="$(rwa_n 0 --json block "$H")"
SIGNERS="$(echo "$B" | count_signers)"
(( SIGNERS >= 3 )) || fail "高度 $H 的提交证书只有 $SIGNERS 个签名，四个等权验证者至少要 3 个"
LCH="$(echo "$B" | field last_commit_hash)"
[[ ${#LCH} -eq 96 && "$LCH" != "$(printf '0%.0s' $(seq 1 96))" ]] || fail "高度 $H 的区块头里没有上一块证书的哈希"
PROPOSERS=""
ALL_ROUND0=1
for h in $((H - 3)) $((H - 2)) $((H - 1)) "$H"; do
  BH="$(rwa_n 1 --json block "$h")"
  PROPOSERS+="$(echo "$BH" | field proposer)"$'\n'
  [[ "$(echo "$BH" | field round)" == "0" ]] || ALL_ROUND0=0
done
if (( ALL_ROUND0 )); then
  [[ "$(printf '%s' "$PROPOSERS" | sort -u | wc -l | tr -d ' ')" == "4" ]] || fail "连续四个第 0 轮确认的区块应出自四个不同的验证者"
fi
ok "高度 $H 的区块在四个节点上相同，证书有 $SIGNERS 个签名；连续四块由四个验证者轮流提议"

step "仓单业务：登记、签发、转移分别提交给不同的节点"
rwa_n 0 register --from warehouse >/dev/null
rwa_n 1 register --from alice >/dev/null
rwa_n 2 register --from bob --wait >/dev/null
for name in warehouse alice bob; do
  for _ in $(seq 1 100); do
    [[ "$(rwa_n 3 --json account "$name" | field registered)" == "true" ]] && break
    sleep 0.2
  done
  [[ "$(rwa_n 3 --json account "$name" | field registered)" == "true" ]] || fail "node3 上 $name 没有登记成功"
done
cat >"$WORK/doc.json" <<'JSON'
{
  "仓单编号": "WR-2026-0301",
  "仓储机构": "示例仓储（模拟）",
  "货物": [{"品名": "铝锭", "规格": "Al99.70", "数量": 25000, "单位": "千克"}],
  "入库日期": "2026-12-24",
  "存放天数": 90
}
JSON
ISS="$(rwa_n 1 --json asset issue --from warehouse --holder alice --days 3650 --doc "$WORK/doc.json" --out "$WORK/long.pkg.json" --wait)"
ASSET="$(echo "$ISS" | field asset_id)"
[[ "$(echo "$ISS" | field tier)" == "dual" ]] || fail "留证 3650 天的仓单应为双签"
TR="$(rwa_n 2 --json asset transfer --from alice --id "$ASSET" --to bob --wait)"
[[ "$(echo "$TR" | field status)" == "confirmed" ]] || fail "转移交易没有确认"
TR_H="$(echo "$TR" | field height)"
wait_height "$TR_H" 30 "${NODES[@]}" || fail "不是每个节点都确认到了转移所在的高度"
for i in "${NODES[@]}"; do
  SHOW="$(rwa_n "$i" --json asset show "$ASSET")"
  [[ "$(echo "$SHOW" | field holder)" == "$BOB" && "$(echo "$SHOW" | field version)" == "1" ]] || fail "node$i 上仓单的持有人或版本不对"
done
ROOT_REF=""
for i in "${NODES[@]}"; do
  R="$(rwa_n "$i" --json block "$TR_H" | field state_root)"
  [[ -z "$ROOT_REF" || "$R" == "$ROOT_REF" ]] || fail "高度 ${TR_H}：node$i 的状态根与其他节点不同"
  ROOT_REF="$R"
done
rwa_n 0 asset audit "$ASSET" >"$WORK/out.txt" || fail "node0 上的审计核验没有通过：$(cat "$WORK/out.txt")"
ok "签发交给 node1，转移交给 node2，四个节点上持有人都是 bob，高度 $TR_H 的状态根相同；node0 上审计核验通过"

step "交易广播：交给一个节点的交易，出块之前就在其余节点的交易池里"
# 只看最后是否确认是查不出广播问题的：交易交给谁，等它轮到出块时照样会打包。
# 所以直接问其余三个节点：这笔交易是不是在它们的交易池里等着。碰巧已经出块的
# 那一次不算数，换一笔再试。
SEEN=0
for attempt in 1 2 3 4 5 6; do
  TXID="$(rwa_n 0 --json pay --from alice --to bob --amount 1rwc | field txid)"
  [[ -n "$TXID" ]] || fail "node0 没有接受转账"
  for _ in 1 2 3 4 5; do
    SEEN=0
    for i in 1 2 3; do
      [[ "$(rwa_n "$i" --json tx "$TXID" 2>/dev/null | field status)" == "pending" ]] && SEEN=$((SEEN + 1))
    done
    (( SEEN == 3 )) && break
    [[ "$(rwa_n 0 --json tx "$TXID" 2>/dev/null | field status)" == "confirmed" ]] && break
    sleep 0.05
  done
  (( SEEN == 3 )) && break
done
(( SEEN == 3 )) || fail "交给 node0 的转账没有出现在其余三个节点的交易池里（试了 $attempt 笔），交易没有广播出去"
ok "交给 node0 的转账在确认之前已经在 node1、node2、node3 的交易池里（第 $attempt 笔）"

step "停掉一个验证者：轮到它提议的高度换轮后继续"
H0="$(max_height "${NODES[@]}")"
STOPPED_AT="$(height 3)"
dc stop node3 >/dev/null 2>&1
FROM=$((H0 + 3)); TO=$((H0 + 7))
wait_height "$TO" 120 0 1 2 || fail "停掉 node3 后，其余三个节点 120 秒内没有确认到高度 $TO"
CHANGED=0
for h in $(seq "$FROM" "$TO"); do
  BH="$(rwa_n 0 --json block "$h")"
  [[ "$(echo "$BH" | field proposer)" != "${VALS[3]}" ]] || fail "高度 $h 的区块出自已停止的 node3"
  [[ "$(echo "$BH" | field round)" == "0" ]] || CHANGED=$((CHANGED + 1))
  (( $(echo "$BH" | count_signers) == 3 )) || fail "高度 $h 的证书应正好有 3 个签名"
done
(( CHANGED >= 1 )) || fail "高度 $FROM 到 $TO 之间必有轮到 node3 提议的高度，却没有一个区块换过轮"
ok "高度 $FROM 到 $TO 全部由其余三个节点确认，其中 $CHANGED 个高度在第 0 轮超时后换轮"

step "重启被停掉的验证者：从别的节点取回缺的区块"
dc start node3 >/dev/null 2>&1
wait_rpc 3
TARGET="$(max_height 0 1 2)"
wait_height "$TARGET" 90 3 || fail "node3 重启后 90 秒内没有追到高度 ${TARGET}（停在 $(height 3)）"
same_block "$TARGET" "${NODES[@]}" >/dev/null
ok "node3 停在高度 ${STOPPED_AT}，重启后追到 ${TARGET}，区块与其他节点相同"

step "2 对 2 分区：两边都凑不够三分之二，停止确认"
for a in 0 1; do
  for b in 2 3; do
    dc exec -T "node$a" iptables -A INPUT -s "${IPS[$b]}" -j DROP || fail "node$a 上设置 iptables 失败"
    dc exec -T "node$a" iptables -A OUTPUT -d "${IPS[$b]}" -j DROP
    dc exec -T "node$b" iptables -A INPUT -s "${IPS[$a]}" -j DROP
    dc exec -T "node$b" iptables -A OUTPUT -d "${IPS[$a]}" -j DROP
  done
done
sleep 6 # 分区那一刻已经凑够票的高度可以确认完
BEFORE=(); for i in "${NODES[@]}"; do BEFORE+=("$(height "$i")"); done
sleep 15
ROUND="$(rwa_n 0 --json consensus | field round)"
for i in "${NODES[@]}"; do
  NOW="$(height "$i")"
  [[ "$NOW" == "${BEFORE[$i]}" ]] || fail "分区期间 node$i 从高度 ${BEFORE[$i]} 涨到了 $NOW"
  [[ "$(rwa_n "$i" --json status | field peers)" == "1" ]] || fail "分区期间 node$i 应只连着同侧的一个节点"
done
ok "分区 21 秒，四个节点停在高度 ${BEFORE[*]}，没有新区块；node0 已换到第 $ROUND 轮"

step "恢复网络：各节点重新连上并收敛"
for i in "${NODES[@]}"; do dc exec -T "node$i" iptables -F; done
HEALED=$SECONDS
TARGET=$(( $(max_height "${NODES[@]}") + 4 ))
wait_height "$TARGET" 120 "${NODES[@]}" || fail "恢复后 120 秒内四个节点没有都确认到高度 ${TARGET}（现在 $(height 0) $(height 1) $(height 2) $(height 3)）"
same_block "$TARGET" "${NODES[@]}" >/dev/null
ok "恢复后 $((SECONDS - HEALED)) 秒内四个节点都确认到高度 ${TARGET}，区块相同"

step "四个节点同时强杀，只回来三个：缺哪一个都继续出块"
# 全体停机后，正在进行的那个高度只能靠各节点磁盘上的签名记录接着走：自己签过
# 的票、预提交时存下的区块正文和预投票。缺席的正好是那个区块的提议者时，正文
# 只在别的节点的签名记录里。四个节点轮流缺席一次。
for missing in "${NODES[@]}"; do
  H="$(max_height "${NODES[@]}")"
  dc kill -s KILL node0 node1 node2 node3 >/dev/null 2>&1
  BACK=()
  for i in "${NODES[@]}"; do
    [[ "$i" == "$missing" ]] && continue
    dc start "node$i" >/dev/null 2>&1
    BACK+=("$i")
  done
  for i in "${BACK[@]}"; do wait_rpc "$i"; done
  # 连着四个高度里必有一个轮到缺席的节点提议，要换轮才能过去。
  wait_height $((H + 4)) 120 "${BACK[@]}" ||
    fail "四个节点同时停下后只启动了 node${BACK[*]}，120 秒内没有确认到高度 $((H + 4))（停机前是 ${H}）"
  dc start "node$missing" >/dev/null 2>&1
  wait_rpc "$missing"
  TARGET="$(max_height "${BACK[@]}")"
  wait_height "$TARGET" 90 "${NODES[@]}" || fail "node$missing 回来后 90 秒内没有追到高度 ${TARGET}（停在 $(height "$missing")）"
  same_block "$TARGET" "${NODES[@]}" >/dev/null
done
ok "四次全体强杀，每次缺一个不同的节点：其余三个都从停下的地方接着出块，缺席的节点回来后追上，确认到高度 $TARGET"

step "强杀并重启：签名记录在磁盘上，重启后不会对同一位置签出不同内容"
for i in 1 2 0 3; do
  dc kill -s KILL "node$i" >/dev/null 2>&1
  sleep 1.5
  dc start "node$i" >/dev/null 2>&1
  wait_rpc "$i"
  wait_height $(( $(max_height "${NODES[@]}") + 2 )) 90 "${NODES[@]}" || fail "强杀 node$i 并重启后链没有继续"
done
TARGET="$(max_height "${NODES[@]}")"
wait_height "$TARGET" 60 "${NODES[@]}" || fail "强杀重启后节点没有收敛"
same_block "$TARGET" "${NODES[@]}" >/dev/null
dc logs --no-log-prefix >"$WORK/all.log" 2>&1
grep -q "矛盾" "$WORK/all.log" && fail "有节点报告了同一位置的矛盾消息：$(grep "矛盾" "$WORK/all.log" | head -3)"
grep -q "panic" "$WORK/all.log" && fail "有节点崩溃：$(grep -A3 "panic" "$WORK/all.log" | head -8)"
ok "四个节点各被强杀一次，重启后都继续参与，确认到高度 ${TARGET}；全部日志里没有矛盾签名的报告"

step "停止测试网，从创世重放 node3 的链"
FINAL="$(max_height "${NODES[@]}")"
wait_height "$FINAL" 30 "${NODES[@]}" || fail "停止前节点没有收敛"
FINAL_ID="$(same_block "$FINAL" "${NODES[@]}")"
dc stop >/dev/null 2>&1
dc run --rm --no-deps -T --entrypoint /usr/local/bin/rwad node3 \
  replay --home /node --data /data --out /tmp/replay --verbose >"$WORK/replay.txt" 2>&1 || fail "重放失败：$(tail -5 "$WORK/replay.txt")"
grep -q "均与源链一致" "$WORK/replay.txt" || fail "重放没有报告一致"
SHORT_ID="$(awk -v h="$FINAL" '$1 == "高度" && $2 == h {print $6}' "$WORK/replay.txt")"
[[ -n "$SHORT_ID" && "$FINAL_ID" == "$SHORT_ID"* ]] || fail "重放得到的高度 $FINAL 的区块（${SHORT_ID}）与运行时的 $FINAL_ID 不符"
ok "$(grep '重放完成' "$WORK/replay.txt" | sed 's/  */ /g')；每块的提交证书重新验过，高度 $FINAL 的区块与运行时一致"

passed M3
