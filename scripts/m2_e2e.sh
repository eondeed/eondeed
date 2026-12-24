#!/usr/bin/env bash
# M2 端到端验收：用真实的 rwad 和 rwa 走一遍仓单业务，也是答辩演示的流程。
#
#   同一发行人签发两张仓单，货物都只存放 90 天，一张留证 1 年，一张留证 10 年
#   -> 持有人用同一个钱包转让：前者单签即可，后者少一个签名就被节点拒绝
#   -> 受让人核销 -> 审计方获授权后对照历史高度的链上承诺核验资料
#   -> 改动资料的一个字段即失败 -> 凭历史交易本身核验整张仓单的授权链
#   -> 停止节点，从创世重放
#
# 所有数据写在临时目录里，结束后自动删除。环境变量见 e2e_lib.sh。

E2E_NAME=m2-e2e
# shellcheck source=scripts/e2e_lib.sh
source "$(dirname "$0")/e2e_lib.sh"

# expect_fail <期望出现的文字> <命令...>：命令必须失败，且输出里有这段文字。
expect_fail() {
  local want="$1"
  shift
  if "$@" >"$WORK/out.txt" 2>&1; then fail "这条命令本应失败：$*"; fi
  grep -q "$want" "$WORK/out.txt" || fail "失败原因里没有“$want”：$(cat "$WORK/out.txt")"
}

# count_sigs：从 --json 输出里数出交易带了几个签名。
count_sigs() { grep -c -E '"(ML-DSA-44|SLH-DSA-SHA2-128s)"' || true; }

# ---------------------------------------------------------------------------

step "编译"
go build -o bin/ ./cmd/...
ok "bin/rwad、bin/rwa、bin/rwabench"

step "生成账户、创世并启动节点"
for name in warehouse alice bob auditor validator; do
  rwa keys new "$name" >/dev/null
done
addr() { rwa --json keys show "$1" | field address; }
WAREHOUSE="$(addr warehouse)"; ALICE="$(addr alice)"; BOB="$(addr bob)"; AUDITOR="$(addr auditor)"
rwad init --home "$NODE_HOME" --chain-id rwa-lab-1 --operator "$(addr validator)" \
  --alloc "$WAREHOUSE:100rwc" --alloc "$ALICE:100rwc" --alloc "$BOB:100rwc" --alloc "$AUDITOR:100rwc" \
  --block-interval-ms 500 >/dev/null
start_node
MIN_DAYS="$(rwa --json status >/dev/null && grep -o '"dual_sig_min_days": *[0-9]*' "$NODE_HOME/genesis.json" | grep -o '[0-9]*$')"
[[ "$MIN_DAYS" == "3650" ]] || fail "创世参数 dual_sig_min_days 应为 3650，实际 $MIN_DAYS"
ok "发行人、持有人、受让人、审计方各有 100 RWC；双签阈值 3650 天"

step "四个账户登记公钥"
rwa register --from warehouse >/dev/null
rwa register --from alice >/dev/null
rwa register --from bob >/dev/null
rwa register --from auditor --wait >/dev/null
for name in warehouse alice bob auditor; do
  for _ in $(seq 1 50); do
    [[ "$(rwa --json account "$name" | field registered)" == "true" ]] && break
    sleep 0.1
  done
  [[ "$(rwa --json account "$name" | field registered)" == "true" ]] || fail "$name 没有登记成功"
done
ok "四个账户都已登记 ML-DSA-44、SLH-DSA 和 ML-KEM-768 公钥"

step "发行人签发两张仓单：货物都存放 90 天，留证分别为 1 年和 10 年"
cat >"$WORK/doc-short.json" <<'JSON'
{
  "仓单编号": "WR-2026-0001",
  "仓储机构": "示例仓储（模拟）",
  "存货人": "示例贸易（模拟）",
  "货物": [{"品名": "电解铜", "规格": "Cu-CATH-1", "数量": 25000, "单位": "千克"}],
  "估值_分": 187500000,
  "入库日期": "2026-12-24",
  "存放天数": 90
}
JSON
sed 's/WR-2026-0001/WR-2026-0002/; s/电解铜/铝锭/; s/Cu-CATH-1/Al99.70/' "$WORK/doc-short.json" >"$WORK/doc-long.json"
SHORT_PKG="$WORK/short.pkg.json"; LONG_PKG="$WORK/long.pkg.json"
ISS_S="$(rwa --json asset issue --from warehouse --holder alice --days 365 --doc "$WORK/doc-short.json" --out "$SHORT_PKG" --wait)"
ISS_L="$(rwa --json asset issue --from warehouse --holder alice --days 3650 --doc "$WORK/doc-long.json" --out "$LONG_PKG" --wait)"
SHORT="$(echo "$ISS_S" | field asset_id)"; LONG="$(echo "$ISS_L" | field asset_id)"
[[ ${#SHORT} -eq 96 && ${#LONG} -eq 96 && "$SHORT" != "$LONG" ]] || fail "资产 ID 不对"
[[ "$(echo "$ISS_S" | field tier)" == "single" ]] || fail "留证 365 天的仓单应为单签"
[[ "$(echo "$ISS_L" | field tier)" == "dual" ]] || fail "留证 3650 天的仓单应为双签"
[[ "$(echo "$ISS_S" | count_sigs)" == "1" && "$(echo "$ISS_L" | count_sigs)" == "2" ]] || fail "两笔签发交易应分别带 1 个和 2 个签名"
ISSUE_HEIGHT="$(echo "$ISS_L" | field height)"
SHOW="$(rwa --json asset show "$LONG")"
[[ "$(echo "$SHOW" | field holder)" == "$ALICE" && "$(echo "$SHOW" | field issuer)" == "$WAREHOUSE" ]] || fail "仓单的发行人或持有人不对"
[[ "$(echo "$SHOW" | field status)" == "active" && "$(echo "$SHOW" | field version)" == "0" ]] || fail "新签发的仓单应为有效、版本 0"
grep -q "电解铜" "$SHORT_PKG" && fail "资料包里出现了明文"
ok "单签签发 $(echo "$ISS_S" | field size) 字节，双签签发 $(echo "$ISS_L" | field size) 字节；链上只有承诺，资料在加密的资料包里"

step "阈值边界：留证 3,649 天单签，3,650 天双签"
ISS_E="$(rwa --json asset issue --from warehouse --holder warehouse --days 3649 --doc "$WORK/doc-short.json" --wait)"
[[ "$(echo "$ISS_E" | field tier)" == "single" && "$(echo "$ISS_E" | count_sigs)" == "1" ]] || fail "3649 天应为单签"
# 不给 --out 时资料包存在钱包目录下，以资产 ID 命名。
[[ -f "$RWA_HOME/packages/$(echo "$ISS_E" | field asset_id).json" ]] || fail "资料包没有存到钱包目录"
expect_fail "1 到 36500" rwa asset issue --from warehouse --holder alice --days 0 --doc "$WORK/doc-short.json"
expect_fail "整数" rwa asset issue --from warehouse --holder alice --days 30 --doc <(echo '{"估值": 1875000.5}')
# 节点拒绝签发时不留下资料包；--out 指向已有文件时不覆盖。
expect_fail "余额不足" rwa asset issue --from warehouse --holder alice --days 30 --doc "$WORK/doc-short.json" \
  --out "$WORK/rejected.pkg.json" --tip 999999999999
[[ ! -e "$WORK/rejected.pkg.json" ]] || fail "签发被节点拒绝后资料包没有删除"
cp "$SHORT_PKG" "$WORK/short.pkg.bak"
expect_fail "已存在" rwa asset issue --from warehouse --holder alice --days 30 --doc "$WORK/doc-short.json" --out "$SHORT_PKG"
cmp -s "$SHORT_PKG" "$WORK/short.pkg.bak" || fail "已有的资料包被改动了"
ok "3,649 天的仓单是单签，上一步 3,650 天的是双签；天数为 0 或资料里有小数时钱包拒绝签发"

step "持有人收到资料包，核对它与链上的承诺一致"
rwa doc verify --package "$SHORT_PKG" --as alice >/dev/null || fail "alice 核对短期仓单的资料未通过"
rwa doc verify --package "$LONG_PKG" --as alice --show >"$WORK/out.txt" || fail "alice 核对长期仓单的资料未通过"
grep -q "铝锭" "$WORK/out.txt" || fail "解密出的资料内容不对"
expect_fail "没有授权" rwa doc verify --package "$LONG_PKG" --as bob
ok "alice 解密后重算的承诺与链上一致；没有授权的 bob 打不开"

step "转让给 bob：短期仓单单签即可"
rwa doc grant --package "$SHORT_PKG" --as alice --to bob >/dev/null || fail "授权 bob 失败"
rwa doc grant --package "$LONG_PKG" --as alice --to bob >/dev/null || fail "授权 bob 失败"
rwa doc verify --package "$LONG_PKG" --as bob >/dev/null || fail "bob 获授权后核对资料未通过"
MOVE_S="$(rwa --json asset transfer --from alice --id "$SHORT" --to bob --wait)"
[[ "$(echo "$MOVE_S" | count_sigs)" == "1" ]] || fail "短期仓单的转移应只带 1 个签名"
[[ "$(rwa --json asset show "$SHORT" | field holder)" == "$BOB" ]] || fail "短期仓单没有转到 bob 名下"
ok "单签转移 $(echo "$MOVE_S" | field size) 字节，手续费 $(echo "$MOVE_S" | field fee)"

step "同一个钱包转让长期仓单：少一个签名就被节点拒绝"
expect_fail "签名算法集合不符" rwa asset transfer --from alice --id "$LONG" --to bob --omit-slhdsa
SHOW="$(rwa --json asset show "$LONG")"
[[ "$(echo "$SHOW" | field holder)" == "$ALICE" && "$(echo "$SHOW" | field version)" == "0" ]] || fail "被拒绝的转移改动了仓单"
MOVE_L="$(rwa --json asset transfer --from alice --id "$LONG" --to bob --wait)"
[[ "$(echo "$MOVE_L" | count_sigs)" == "2" ]] || fail "长期仓单的转移应带 2 个签名"
SHOW="$(rwa --json asset show "$LONG")"
[[ "$(echo "$SHOW" | field holder)" == "$BOB" && "$(echo "$SHOW" | field version)" == "1" ]] || fail "长期仓单没有转到 bob 名下"
[[ "$(echo "$SHOW" | field tier)" == "dual" ]] || fail "转移不应改变签名等级"
ok "只带 ML-DSA-44 被拒绝，仓单不变；补上 SLH-DSA 后转移成功，$(echo "$MOVE_L" | field size) 字节，手续费 $(echo "$MOVE_L" | field fee)"

step "前持有人不能再动仓单"
expect_fail "不是仓单的当前持有人" rwa asset transfer --from alice --id "$LONG" --to auditor
expect_fail "不是仓单的当前持有人" rwa asset redeem --from alice --id "$LONG"
expect_fail "不能把仓单转给自己" rwa asset transfer --from bob --id "$LONG" --to bob
ok "alice 转出后既不能再转移也不能核销"

step "bob 核销两张仓单；重复核销和核销后转移都被拒绝"
RED_S="$(rwa --json asset redeem --from bob --id "$SHORT" --wait)"
expect_fail "签名算法集合不符" rwa asset redeem --from bob --id "$LONG" --omit-slhdsa
RED_L="$(rwa --json asset redeem --from bob --id "$LONG" --wait)"
[[ "$(echo "$RED_S" | count_sigs)" == "1" && "$(echo "$RED_L" | count_sigs)" == "2" ]] || fail "核销交易的签名数不对"
SHOW="$(rwa --json asset show "$LONG")"
[[ "$(echo "$SHOW" | field status)" == "redeemed" && "$(echo "$SHOW" | field version)" == "2" ]] || fail "核销后的状态或版本不对"
expect_fail "已核销" rwa asset redeem --from bob --id "$LONG"
expect_fail "已核销" rwa asset transfer --from bob --id "$LONG" --to alice
[[ "$(rwa --json asset show "$LONG" | field version)" == "2" ]] || fail "被拒绝的操作改动了仓单"
[[ "$(rwa asset list bob | grep -c "已核销")" == "2" ]] || fail "bob 名下应有两张已核销的仓单"
[[ "$(rwa asset list alice | grep -c "版本")" == "0" ]] || fail "alice 名下不应再有仓单"
ok "单签核销 $(echo "$RED_S" | field size) 字节，双签核销 $(echo "$RED_L" | field size) 字节；核销后仓单不能再流转"

step "审计方获授权后，对照历史高度的链上承诺核验资料"
expect_fail "没有授权" rwa doc verify --package "$LONG_PKG" --as auditor
rwa doc grant --package "$LONG_PKG" --as bob --to auditor >/dev/null || fail "授权审计方失败"
rwa doc verify --package "$LONG_PKG" --as auditor --height "$ISSUE_HEIGHT" --out "$WORK/plain.json" >"$WORK/out.txt" \
  || fail "审计方对照签发高度核验未通过：$(cat "$WORK/out.txt")"
grep -q "有效，版本 0" "$WORK/out.txt" || fail "签发高度的仓单应为有效、版本 0"
rwa doc verify --package "$LONG_PKG" --as auditor >"$WORK/out.txt" || fail "审计方对照链头核验未通过"
grep -q "已核销，版本 2" "$WORK/out.txt" || fail "链头的仓单应为已核销、版本 2"
ROOT_AT="$(rwa --json block "$ISSUE_HEIGHT" | field state_root)"
rwa proof get --asset "$LONG" --height "$ISSUE_HEIGHT" --out "$WORK/long.proof.json" >/dev/null
rwa doc verify --plain "$WORK/plain.json" --proof "$WORK/long.proof.json" --root "$ROOT_AT" >/dev/null \
  || fail "用保存的证明文件和可信状态根核验未通过"
rwa proof verify --file "$WORK/long.proof.json" --root "$ROOT_AT" >"$WORK/out.txt" || fail "仓单的状态证明未通过"
grep -q "存证 3650 天" "$WORK/out.txt" || fail "仓单证明的结论不对"
ok "核销之后，审计方仍能对照高度 $ISSUE_HEIGHT 和链头的承诺核验资料原文"

step "改动资料的一个字段即失败"
sed 's/"数量": 25000/"数量": 25001/' "$WORK/plain.json" >"$WORK/bad-plain.json"
cmp -s "$WORK/plain.json" "$WORK/bad-plain.json" && fail "没有改到资料"
expect_fail "不一致" rwa doc verify --plain "$WORK/bad-plain.json"
SALT="$(field salt <"$WORK/plain.json")"
sed "s/$SALT/$(flip_last "$SALT")/" "$WORK/plain.json" >"$WORK/bad-salt.json"
expect_fail "不一致" rwa doc verify --plain "$WORK/bad-salt.json"
CT="$(field ciphertext <"$LONG_PKG")"
sed "s/$CT/$(flip_last "$CT")/" "$LONG_PKG" >"$WORK/bad.pkg.json"
expect_fail "被改动过" rwa doc verify --package "$WORK/bad.pkg.json" --as auditor
sed "s/$LONG/$SHORT/" "$WORK/plain.json" >"$WORK/bad-asset.json"
expect_fail "不一致" rwa doc verify --plain "$WORK/bad-asset.json"
rwa doc verify --plain "$WORK/plain.json" >/dev/null || fail "未改动的明文资料应通过"
ok "改数量、改盐、改密文、把资料挪到另一张仓单，校验都失败；原文通过"

step "凭历史交易本身核验整张仓单的授权链"
rwa asset audit "$LONG" --out "$WORK/long.bundle.json" >"$WORK/out.txt" || fail "长期仓单的历史核验未通过：$(cat "$WORK/out.txt")"
grep -q "3 步" "$WORK/out.txt" || fail "长期仓单的历史应有 3 步"
[[ "$(grep -c "ML-DSA-44 + SLH-DSA-SHA2-128s" "$WORK/out.txt")" -ge 4 ]] || fail "长期仓单的每一步都应是双签"
LONG_BYTES="$(grep -o "交易共 [0-9]* 字节" "$WORK/out.txt" | grep -o '[0-9]*')"
rwa asset audit "$SHORT" >"$WORK/out.txt" || fail "短期仓单的历史核验未通过"
SHORT_BYTES="$(grep -o "交易共 [0-9]* 字节" "$WORK/out.txt" | grep -o '[0-9]*')"
rwa asset audit --file "$WORK/long.bundle.json" >/dev/null || fail "从文件核验证据包未通过"
HEAD_ROOT="$(grep -o '"state_root": "[0-9a-f]*"' "$WORK/long.bundle.json" | tail -1 | grep -o '[0-9a-f]\{96\}')"
rwa asset audit --file "$WORK/long.bundle.json" --root "$HEAD_ROOT" >/dev/null || fail "用可信状态根核验证据包未通过"
sed 's/"dual_sig_min_days": 3650/"dual_sig_min_days": 0/' "$WORK/long.bundle.json" >"$WORK/bad1.bundle.json"
expect_fail "仓单要求" rwa asset audit --file "$WORK/bad1.bundle.json"
sed "s/\"asset_id\": \"$LONG\"/\"asset_id\": \"$SHORT\"/" "$WORK/long.bundle.json" >"$WORK/bad2.bundle.json"
expect_fail "核验失败" rwa asset audit --file "$WORK/bad2.bundle.json"
expect_fail "状态根" rwa asset audit --file "$WORK/long.bundle.json" --root "$(flip_last "$HEAD_ROOT")"
[[ "$(rwa asset history "$LONG" | grep -c "^版本")" == "3" ]] || fail "历史查询应列出 3 步"
ok "签发、转移、核销逐笔验签并重建出与链上相同的记录；三步交易共 $SHORT_BYTES 字节（单签）对 $LONG_BYTES 字节（双签）"

step "停止节点，从创世重放"
BEFORE="$(rwa --json status)"
stop_node
rwad replay --home "$NODE_HOME" --out "$WORK/replay" >"$WORK/out.txt" || fail "重放失败：$(cat "$WORK/out.txt")"
grep -q "均与源链一致" "$WORK/out.txt" || fail "重放没有给出一致性结论"
ok "$(head -1 "$WORK/out.txt" | sed 's/  */ /g')"

step "重启节点，仓单、索引和证据都还在"
start_node
[[ "$(rwa --json status | field height)" -ge "$(echo "$BEFORE" | field height)" ]] || fail "重启后高度回退了"
SHOW="$(rwa --json asset show "$LONG")"
[[ "$(echo "$SHOW" | field status)" == "redeemed" && "$(echo "$SHOW" | field holder)" == "$BOB" ]] || fail "重启后仓单状态变了"
[[ "$(rwa asset list bob | grep -c "已核销")" == "2" ]] || fail "重启后 bob 名下的仓单不对"
rwa asset audit --file "$WORK/long.bundle.json" >/dev/null || fail "重启后证据包不再通过"
rwa doc verify --package "$LONG_PKG" --as auditor --height "$ISSUE_HEIGHT" >/dev/null || fail "重启后资料核验不再通过"
stop_node
ok "仓单记录、持有索引、历史证据和资料核验都与重启前一致"

printf '\nM2 端到端验收全部通过（%d 步）。\n' "$STEP"
