#!/usr/bin/env bash
# 实验矩阵：四个验证者各跑在一个容器里，对每一种"组别 × 长期仓单占比 ×
# 到达率 × 网络条件"重复若干轮。每一轮都从创世重新启动，重放同一份预签名负载。
#
#   编译并构建镜像 -> 对每个组别和占比：生成负载（有缓存）、生成测试网
#   -> 对每个到达率、网络条件和轮次：启动四个容器、设置限速、压测、停止并删卷
#   -> 汇总出表和图
#
# 结果写在 bench/results/<名字>/ 下，每次运行一个子目录。已经有结果的运行会
# 跳过，所以中断后用同一个 BENCH_NAME 再执行就能接着跑。
#
# 正式的实验矩阵用 scripts/bench_matrix.sh，它按轮次反复调用本脚本。
#
# 需要 Docker、Docker Compose 和 python3。测试网占用 10.77.0.0/24 网段和宿主机
# 127.0.0.1 上的四个连续端口。
#
# 环境变量（都有默认值）：
#   BENCH_NAME      结果目录名，默认按当前时间取
#   BENCH_GROUPS    组别，默认 "A B C"。A 从不双签，B 总是双签，C 按存证期限分级
#   BENCH_SHARES    长期仓单占比（百分数），默认 "0 25 50 75 100"
#   BENCH_RATES     到达率（笔每秒），默认 "60"。0 表示不限速，用来测饱和吞吐
#   BENCH_NETEMS    网络条件，默认 "none"。限速写成 带宽:单向延迟，例如 "20mbit:50ms"
#   BENCH_ROUNDS    每种配置重复的轮数，默认 5
#   BENCH_WARMUP    预热秒数，默认 10
#   BENCH_DURATION  测量窗口秒数，默认 60
#   BENCH_DRAIN     停止发送后最多再等的秒数，默认 30
#   BENCH_LANES     负载的序列条数，默认 2000
#   BENCH_SEED      负载的随机种子，默认 1
#   BENCH_PROPOSE_MS  等提议的时间。默认不限速的网络用 3000，限速的网络用 10000
#   BENCH_SIGCACHE  节点的验签缓存容量，默认 200000，0 表示关闭
#   BENCH_PORT      四个节点 RPC 的起始端口，默认 18545
#   BENCH_KEEP      设为 1 时保留临时目录，便于排查
#   BENCH_LOGS      设为 1 时每次运行都保存四个节点的日志（默认只在失败时保存）
#
# 宿主机上别的程序抢 CPU 时，节点跑得慢，CPU、验签和确认时间这些计时类的结果
# 会失真。为此做三件事：
#   BENCH_MIN_IDLE      每次运行开始前等宿主机空下来：空闲 CPU 连续三次取样都不
#                       低于这个百分数，默认 50，0 表示不等
#   BENCH_QUIET_WAIT    最多等多少秒，默认 900。到时还没空下来就停止整个脚本
#                       （退出码 3），之后用同样的参数再执行会接着跑
#   BENCH_PROBE_MAX_US  判断一次运行是否受了干扰。共识投票的 ML-DSA-65 验签在
#                       所有配置下是同一种计算，窗口内它平均每次用的微秒数超过
#                       这个值就算受干扰，默认 235（安静时约 180），0 表示不判断
#   BENCH_ATTEMPTS      受干扰的运行重跑，这是每次运行最多跑几遍，默认 3。被替换
#                       的结果移到结果目录的 _disturbed/ 下。跑满仍受干扰的保留
#                       最后一遍，汇总时会标出来
#   BENCH_REDO          设为 1 时，把已有结果里受干扰的那些也移走重跑
#
# Docker 存数据的盘写满时，虚拟机里的写入会出错，Docker 引擎随后不再回应，
# docker 命令会一直等下去（2026-12-24 出过一次，脚本挂了近五个小时）。为此：
#   BENCH_MIN_FREE_GB   每次运行开始前，Docker 数据所在的盘和仓库所在的盘至少要
#                       剩这么多 GiB，默认 10，0 表示不检查
# 每次运行开始前还会确认 Docker 引擎有回应，每条 docker compose 命令最多等
# 300 秒。磁盘不够或 Docker 没有回应时停止整个脚本（退出码 4），处理好之后用
# 同样的参数再执行会接着跑。

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

NAME="${BENCH_NAME:-$(date +%Y%m%d-%H%M%S)}"
GROUPS_LIST="${BENCH_GROUPS:-A B C}"
SHARES="${BENCH_SHARES:-0 25 50 75 100}"
RATES="${BENCH_RATES:-60}"
NETEMS="${BENCH_NETEMS:-none}"
ROUNDS="${BENCH_ROUNDS:-5}"
WARMUP="${BENCH_WARMUP:-10}"
DURATION="${BENCH_DURATION:-60}"
DRAIN="${BENCH_DRAIN:-30}"
LANES="${BENCH_LANES:-2000}"
SEED="${BENCH_SEED:-1}"
SIGCACHE="${BENCH_SIGCACHE:-200000}"
PORT="${BENCH_PORT:-18545}"
MIN_IDLE="${BENCH_MIN_IDLE:-50}"
QUIET_WAIT="${BENCH_QUIET_WAIT:-900}"
PROBE_MAX_US="${BENCH_PROBE_MAX_US:-235}"
ATTEMPTS="${BENCH_ATTEMPTS:-3}"
REDO="${BENCH_REDO:-0}"
MIN_FREE_GB="${BENCH_MIN_FREE_GB:-10}"
DC_LIMIT=300

OUT="$ROOT/bench/results/$NAME"
WORKLOADS="$ROOT/bench/workloads"
PROJECT=rwa-bench
IPS=(10.77.0.10 10.77.0.11 10.77.0.12 10.77.0.13)
WORK="$(mktemp -d "${TMPDIR:-/tmp}/rwa-bench.XXXXXX")"
NET=""
RPCS="http://127.0.0.1:$PORT,http://127.0.0.1:$((PORT + 1)),http://127.0.0.1:$((PORT + 2)),http://127.0.0.1:$((PORT + 3))"

# kill_tree <进程号>：结束一个由本脚本启动的进程和它的所有后代，先结束上层。
kill_tree() {
  local c kids
  kids="$(pgrep -P "$1" 2>/dev/null || true)"
  kill "$1" 2>/dev/null || true
  for c in $kids; do kill_tree "$c"; done
}

# limit <秒数> <命令...>：限时执行。到时还没结束就结束它，返回值是 143。
# 标准输入原样传给命令。
limit() {
  local secs="$1" rc=0 pid timer
  shift
  "$@" <&0 &
  pid=$!
  ( sleep "$secs"; kill_tree "$pid" ) >/dev/null 2>&1 &
  timer=$!
  wait "$pid" || rc=$?
  kill_tree "$timer"
  wait "$timer" 2>/dev/null || true
  return "$rc"
}

dc() {
  limit "$DC_LIMIT" env RWA_TESTNET_DIR="$NET" RWA_RPC_RATE=0 RWA_SIGCACHE="$SIGCACHE" \
    RWA_RPC_PORT0="$PORT" RWA_RPC_PORT1="$((PORT + 1))" RWA_RPC_PORT2="$((PORT + 2))" RWA_RPC_PORT3="$((PORT + 3))" \
    docker compose -p "$PROJECT" -f "$ROOT/deploy/docker-compose.yml" "$@"
}

# docker_alive：Docker 引擎 10 秒内有没有回应。引擎卡死时 docker 命令会一直等，
# 所以直接向它的套接字发一个带时限的请求。没有 curl 或不是本机套接字时不检查。
docker_alive() {
  local sock="${DOCKER_HOST:-unix:///var/run/docker.sock}"
  [[ "$sock" == unix://* ]] || return 0
  command -v curl >/dev/null || return 0
  [[ "$(curl -s -m 10 --unix-socket "${sock#unix://}" http://localhost/_ping 2>/dev/null)" == "OK" ]]
}

# free_gb <路径>：这个路径所在的盘还剩多少 GiB，取整。
free_gb() { df -Pk "$1" 2>/dev/null | awk 'NR == 2 {printf "%d", $4 / 1048576}'; }

# Docker 存数据的地方：Docker Desktop 在用户目录下，Linux 上在 /var/lib/docker。
DOCKER_DATA="$HOME"
for d in "$HOME/Library/Containers/com.docker.docker" /var/lib/docker; do
  if [[ -d "$d" ]]; then DOCKER_DATA="$d"; break; fi
done

# check_env：Docker 有回应、磁盘够用才返回成功，否则说明原因并返回失败。
check_env() {
  local d f
  if ! docker_alive; then
    say "Docker 引擎 10 秒内没有回应，停止。重启 Docker 后用同样的参数再执行会接着跑"
    return 1
  fi
  (( MIN_FREE_GB > 0 )) || return 0
  for d in "$DOCKER_DATA" "$ROOT"; do
    f="$(free_gb "$d")"
    if (( ${f:-0} < MIN_FREE_GB )); then
      say "$d 所在的盘只剩 ${f:-0} GiB，要求至少 $MIN_FREE_GB GiB，停止。腾出空间后用同样的参数再执行会接着跑"
      return 1
    fi
  done
}

# BENCH_DONE 在脚本走到最后时置 1。没有走到那里就退出的，退出码一律不是 0：
# macOS 自带的 bash 3.2 因“未绑定的变量”退出时退出码是 0，只看退出码的调用者
# （bench_matrix.sh）会把半途退出当成这一批跑完了。
BENCH_DONE=0
BENCH_RC=0
cleanup() {
  if [[ -n "$NET" ]] && docker_alive; then dc down -v --remove-orphans >/dev/null 2>&1 || true; fi
  if [[ "${BENCH_KEEP:-0}" == "1" ]]; then
    echo "临时目录保留在 $WORK"
  else
    rm -rf "$WORK"
  fi
  if [[ "$BENCH_DONE" != "1" && "$BENCH_RC" == "0" ]]; then
    printf '错误：压测脚本半途退出，没有执行完\n' >&2
    BENCH_RC=1
  fi
  exit "$BENCH_RC"
}
trap 'BENCH_RC=$?; cleanup' EXIT

die() { printf '错误：%s\n' "$1" >&2; exit 1; }
say() { printf '%s %s\n' "$(date +%H:%M:%S)" "$1"; }

# 从带缩进的 JSON 里取一个顶层字段的值。
field() { sed -n "s/^ *\"$1\": *\"\{0,1\}\([^\",]*\)\"\{0,1\},\{0,1\}\$/\1/p" | head -1; }
status_field() { RWA_RPC="http://127.0.0.1:$((PORT + $1))" "$ROOT/bin/rwa" --json status 2>/dev/null | field "$2"; }

# wait_ready <秒数>：等四个节点都连上其余三个，并且都确认到第 2 块。
wait_ready() {
  local deadline=$((SECONDS + $1)) i h p okay
  while (( SECONDS < deadline )); do
    okay=1
    for i in 0 1 2 3; do
      h="$(status_field "$i" height)"; p="$(status_field "$i" peers)"
      (( ${h:-0} >= 2 && ${p:-0} == 3 )) || okay=0
    done
    (( okay )) && return 0
    sleep 0.5
  done
  return 1
}

netem() {
  local i j peers
  for i in 0 1 2 3; do
    if [[ "$1" == "none" ]]; then
      dc exec -T "node$i" sh -s -- clear < "$ROOT/deploy/netem.sh"
    else
      peers=()
      for j in 0 1 2 3; do [[ "$j" == "$i" ]] || peers+=("${IPS[$j]}"); done
      dc exec -T "node$i" sh -s -- apply "${1%%:*}" "${1##*:}" "${peers[@]}" < "$ROOT/deploy/netem.sh"
    fi
  done
}

# 宿主机最近一分钟的平均负载。记进每次运行的标签，事后可以找出受别的程序
# 干扰的运行。取不到时记 0。
host_load() {
  local v=""
  if [[ -r /proc/loadavg ]]; then v="$(cut -d' ' -f1 /proc/loadavg)"; else v="$(sysctl -n vm.loadavg 2>/dev/null | awk '{print $2}')"; fi
  printf '%s' "${v:-0}"
}

# host_idle：宿主机最近两秒空闲的 CPU 百分数。取不到时当作 100。
host_idle() {
  local v=""
  case "$(uname -s)" in
    Darwin) v="$(top -l 2 -n 0 -s 2 2>/dev/null | awk '/CPU usage/ {v = $7} END {sub("%", "", v); print v}')" ;;
    Linux)  v="$(vmstat 2 2 2>/dev/null | tail -1 | awk '{print $15}')" ;;
  esac
  printf '%s' "${v:-100}"
}

# wait_quiet：等宿主机空下来，连续三次取样都够空闲才算。等不到返回失败。
# 最后一次取样的值留在 IDLE 里。
IDLE=100
wait_quiet() {
  if (( MIN_IDLE <= 0 )); then IDLE="$(host_idle)"; return 0; fi
  local deadline=$((SECONDS + QUIET_WAIT)) okay=0 told=0
  while :; do
    IDLE="$(host_idle)"
    if awk -v a="$IDLE" -v b="$MIN_IDLE" 'BEGIN {exit !(a >= b)}'; then okay=$((okay + 1)); else okay=0; fi
    (( okay >= 3 )) && return 0
    (( SECONDS >= deadline )) && return 1
    if (( okay == 0 )); then
      if (( told == 0 )); then say "    宿主机空闲 CPU 只有 ${IDLE}%，等它空下来（最多 $QUIET_WAIT 秒）"; told=1; fi
      sleep 5
    fi
  done
}

# probe_us <运行目录>：窗口内共识投票（ML-DSA-65）平均每次验签用的微秒数，取整。
# 没有数据时输出 0。
probe_us() {
  python3 -c "
import json, sys
s = json.load(open(sys.argv[1], encoding='utf-8'))
us = [v['total_ms'] / v['count'] * 1000 for v in s.get('verify') or [] if v['alg'] == 'ML-DSA-65' and v['count']]
print(round(us[0]) if us else 0)" "$1/summary.json"
}

disturbed() { (( PROBE_MAX_US > 0 )) && (( $(probe_us "$1") > PROBE_MAX_US )); }

# set_aside <运行名>：把一次受干扰的结果移到 _disturbed/ 下，留作记录。
set_aside() {
  local n=1
  mkdir -p "$OUT/_disturbed"
  while [[ -e "$OUT/_disturbed/$1.$n" ]]; do n=$((n + 1)); done
  mv "$OUT/$1" "$OUT/_disturbed/$1.$n"
}

save_logs() {
  local i
  for i in 0 1 2 3; do dc logs --no-log-prefix "node$i" > "$1/node$i.log" 2>&1 || true; done
}

# ---------------------------------------------------------------------------

command -v docker >/dev/null || die "找不到 docker 命令"
command -v python3 >/dev/null || die "找不到 python3"
check_env || exit 4
limit 60 docker info >/dev/null 2>&1 || die "Docker 没有运行"
for g in $GROUPS_LIST; do
  case "$g" in A|B|C) ;; *) die "组别只能是 A、B、C，给的是 $g" ;; esac
done

# 结果里记下节点代码的版本。有没提交的改动时加上 dirty，这样的结果不能用于论文。
COMMIT="$(git -C "$ROOT" rev-parse --short HEAD 2>/dev/null || echo unknown)"
if [[ -n "$(git -C "$ROOT" status --porcelain -- . ':(exclude)bench/results' 2>/dev/null)" ]]; then COMMIT="$COMMIT-dirty"; fi

say "编译并构建节点镜像（代码版本 ${COMMIT}）"
go build -o bin/ ./cmd/...
ARCH="$(docker version --format '{{.Server.Arch}}')"
mkdir -p "$WORK/image" "$OUT" "$WORKLOADS"
CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -o "$WORK/image/rwad" ./cmd/rwad
cp deploy/Dockerfile "$WORK/image/"
docker build -q -t rwa-node:local "$WORK/image" >/dev/null || die "镜像构建失败"

# 出块账户不参与负载，地址由固定的字符串算出，每次相同。
OPERATORS="$(python3 -c "
import hashlib
print(','.join(hashlib.sha3_384(b'rwa-bench/operator/%d' % i).hexdigest() for i in range(4)))")"

MAX_RATE=0; UNLIMITED=0
for r in $RATES; do
  if [[ "$r" == "0" ]]; then UNLIMITED=1; elif (( r > MAX_RATE )); then MAX_RATE="$r"; fi
done

total=0; done_runs=0; skipped=0; failed=0; redone=0; still=0
for g in $GROUPS_LIST; do for s in $SHARES; do for r in $RATES; do for n in $NETEMS; do
  total=$((total + ROUNDS))
done; done; done; done
say "共 $total 次运行，结果目录 $OUT"

for g in $GROUPS_LIST; do
  case "$g" in A) days=0 ;; B) days=1 ;; C) days=3650 ;; esac
  chain="rwa-bench-$(printf '%s' "$g" | tr 'A-Z' 'a-z')"
  for share in $SHARES; do
    # 负载要够发满预热加测量窗口。不限速时按区块装满来估：单签每笔约 2.6 KB，
    # 双签约 10.4 KB，2 MiB 的区块 2 秒一个。
    txs="$(python3 -c "
import math
dual = {'A': 0.0, 'B': 1.0, 'C': $share / 100}['$g']
secs = $WARMUP + $DURATION
need = $MAX_RATE * secs * 1.1
if $UNLIMITED:
    need = max(need, (2 << 20) / (2583 + (10444 - 2583) * dual) / 2 * secs * 1.2)
print(max(int(math.ceil(need)), $LANES * 3))")"
    wl="$WORKLOADS/$chain-d$days-p$share-l$LANES-n$txs-s$SEED"
    if [[ ! -f "$wl/manifest.json" ]]; then
      say "生成负载：$g 组，长期仓单 $share%，$txs 笔"
      rm -rf "$wl"
      bin/rwabench gen --out "$wl" --chain-id "$chain" --dual-sig-min-days "$days" \
        --long-share "$(python3 -c "print($share / 100)")" --lanes "$LANES" --txs "$txs" --seed "$SEED" \
        > "$WORK/gen.log" 2>&1 || { cat "$WORK/gen.log" >&2; die "负载生成失败"; }
    fi

    for netem_spec in $NETEMS; do
      if [[ "$netem_spec" == "none" ]]; then propose="${BENCH_PROPOSE_MS:-3000}"; else propose="${BENCH_PROPOSE_MS:-10000}"; fi
      netem_label="$(printf '%s' "$netem_spec" | tr ':' '-')"
      NET="$WORK/net-$g-$share-$netem_label"
      rm -rf "$NET"
      bin/rwad testnet --out "$NET" --chain-id "$chain" --operators "$OPERATORS" \
        --hosts "$(IFS=,; echo "${IPS[*]}")" --dual-sig-min-days "$days" \
        --alloc-file "$wl/accounts.json" --timeout-propose-ms "$propose" > "$WORK/testnet.log" 2>&1 \
        || { cat "$WORK/testnet.log" >&2; die "测试网生成失败"; }

      for rate in $RATES; do
        for round in $(seq 1 "$ROUNDS"); do
          run="$g-p$share-r$rate-$netem_label-$round"
          done_runs=$((done_runs + 1))
          if [[ -f "$OUT/$run/summary.json" ]]; then
            if [[ "$REDO" == "1" ]] && disturbed "$OUT/$run"; then
              say "[$done_runs/$total] $run 已有的结果受过干扰（$(probe_us "$OUT/$run") 微秒），移走重跑"
              set_aside "$run"
            else
              skipped=$((skipped + 1))
              continue
            fi
          fi
          attempt=1
          while :; do
            if (( attempt == 1 )); then say "[$done_runs/$total] $run"; else say "[$done_runs/$total] ${run}（第 $attempt 遍）"; fi
            rm -rf "$OUT/$run"
            check_env || exit 4
            dc down -v --remove-orphans >/dev/null 2>&1 || true
            if ! wait_quiet; then
              say "宿主机 $QUIET_WAIT 秒内没有空下来（空闲 CPU ${IDLE}%，要求不低于 ${MIN_IDLE}%），停止。之后用同样的参数再执行会接着跑"
              exit 3
            fi
            check_env || exit 4
            dc up -d > "$WORK/compose.log" 2>&1 || {
              cat "$WORK/compose.log" >&2
              check_env || exit 4
              die "容器启动失败"
            }
            if ! wait_ready 90; then
              mkdir -p "$OUT/$run.failed"; save_logs "$OUT/$run.failed"
              say "    四个节点 90 秒内没有就绪，日志在 $OUT/$run.failed"
              failed=$((failed + 1))
              break
            fi
            netem "$netem_spec"
            sleep 3
            if bin/rwabench run --workload "$wl" --rpc "$RPCS" --rate "$rate" \
                --warmup "${WARMUP}s" --duration "${DURATION}s" --drain "${DRAIN}s" --out "$OUT/$run" \
                --label "group=$g,share=$share,rate=$rate,netem=$netem_label,round=$round,propose_ms=$propose,commit=$COMMIT,attempt=$attempt,host_load=$(host_load),host_idle=$IDLE" \
                > "$WORK/run.log" 2>&1; then
              sed -n 's/^吞吐 */    吞吐 /p; s/^  全部 /    确认时间 /p' "$WORK/run.log"
              if [[ "${BENCH_LOGS:-0}" == "1" ]]; then save_logs "$OUT/$run"; fi
              if disturbed "$OUT/$run"; then
                if (( attempt < ATTEMPTS )); then
                  say "    受干扰：共识验签平均每次 $(probe_us "$OUT/$run") 微秒，超过 ${PROBE_MAX_US}。这一遍移到 _disturbed/，重跑"
                  set_aside "$run"
                  attempt=$((attempt + 1)); redone=$((redone + 1))
                  continue
                fi
                say "    跑了 $ATTEMPTS 遍仍受干扰（共识验签平均每次 $(probe_us "$OUT/$run") 微秒），保留这一遍，汇总时会标出来"
                still=$((still + 1))
              fi
            else
              rm -rf "$OUT/$run"; mkdir -p "$OUT/$run.failed"
              cp "$WORK/run.log" "$OUT/$run.failed/run.log"; save_logs "$OUT/$run.failed"
              say "    压测失败：$(tail -1 "$WORK/run.log")。日志在 $OUT/$run.failed"
              failed=$((failed + 1))
            fi
            break
          done
        done
      done
      dc down -v --remove-orphans >/dev/null 2>&1 || true
      rm -rf "$NET"; NET=""
    done
  done
done

say "运行结束：共 $total 次，其中已有结果跳过 $skipped 次，失败 $failed 次；因受干扰重跑 $redone 遍，仍受干扰 $still 次"
python3 "$ROOT/bench/analyze.py" "$OUT" "$PROBE_MAX_US"
BENCH_DONE=1
(( failed == 0 ))
