#!/usr/bin/env bash
# 正式实验矩阵。按轮次执行：每一轮把全部配置各跑一次，再跑下一轮。机器状态
# 随时间的变化因此摊到所有配置上，不会集中落在某一个配置上。
#
#   配置（7 个）  A 组和 B 组各一个长期占比（这两组的签名方式与占比无关），
#                 C 组五个长期占比
#   条件（4 个）  固定到达率、不限速发送 × 不限速的网络、限速的网络
#   轮次          每个配置在每个条件下重复 BENCH_ROUNDS 轮
#
# 默认一共 7 × 4 × 5 = 140 次运行。
#
# 固定到达率的运行用 600 条序列，预热 10 秒。不限速发送的运行用 2000 条序列，
# 预热 40 秒：开头所有序列同时发出第一笔，在限速网络上全双签的这一批要二十多
# 秒才传完，预热要把这一段盖过去。两种网络用同样的预热，同一份负载。
#
# 中断后用同样的参数再执行会接着跑：已有结果的运行跳过，失败过的运行重试。
# 失败的运行在结果目录里留有 <运行名>.failed 目录。
#
# 宿主机上别的程序抢 CPU 时计时类的结果会失真。scripts/bench.sh 在每次运行前
# 等宿主机空下来，跑完判断是否受了干扰，受干扰的自动重跑；长时间空不下来就
# 停止（退出码 3）。全部跑完后还剩受干扰的运行时，加上 BENCH_REDO=1 再执行
# 一次，只重跑那些。有关的参数见 scripts/bench.sh 开头，这里原样传下去。
#
# Docker 没有回应，或者磁盘空间不够（BENCH_MIN_FREE_GB，默认 10 GiB）时也会
# 停止（退出码 4），处理好之后用同样的参数再执行会接着跑。
#
# 运行期间不要改动仓库里的文件。每次运行都记下代码版本，有未提交的改动时
# 版本号带 dirty。
#
# 环境变量（都有默认值）：
#   BENCH_NAME      结果目录名，默认 main
#   BENCH_ROUNDS    轮数，默认 5
#   BENCH_RATE      固定到达率（笔每秒），默认 60
#   BENCH_NETEM     限速网络的条件，默认 20mbit:50ms
#   BENCH_DURATION  测量窗口秒数，默认 60
#   BENCH_AB_SHARE  A 组和 B 组用的长期占比（百分数），默认 25
#   BENCH_C_SHARES  C 组的长期占比，默认 "0 25 50 75 100"

set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

NAME="${BENCH_NAME:-main}"
ROUNDS="${BENCH_ROUNDS:-5}"
RATE="${BENCH_RATE:-60}"
NETEM="${BENCH_NETEM:-20mbit:50ms}"
DURATION="${BENCH_DURATION:-60}"
AB_SHARE="${BENCH_AB_SHARE:-25}"
C_SHARES="${BENCH_C_SHARES:-0 25 50 75 100}"

FIXED_LANES=600;  FIXED_WARMUP=10
OPEN_LANES=2000;  OPEN_WARMUP=40
DRAIN=120

OUT="$ROOT/bench/results/$NAME"
mkdir -p "$OUT"

# Docker 引擎卡死时 docker 命令会一直等，下面记录环境时就会挂住，所以先问一下。
sock="${DOCKER_HOST:-unix:///var/run/docker.sock}"
if [[ "$sock" == unix://* ]] && command -v curl >/dev/null; then
  if [[ "$(curl -s -m 10 --unix-socket "${sock#unix://}" http://localhost/_ping 2>/dev/null)" != "OK" ]]; then
    printf '%s Docker 引擎 10 秒内没有回应，没有开始。重启 Docker 后再执行\n' "$(date +%H:%M:%S)"
    exit 4
  fi
fi

# 记下运行环境。每执行一次追加一段，续跑时能看出环境有没有变。
{
  echo "记录时间：$(date '+%Y-%m-%d %H:%M:%S %z')"
  dirty=""
  if [[ -n "$(git status --porcelain -- . ':(exclude)bench/results' 2>/dev/null)" ]]; then dirty="（有未提交的改动）"; fi
  echo "代码版本：$(git rev-parse HEAD 2>/dev/null || echo unknown)$dirty"
  echo "操作系统：$(uname -srm)"
  if [[ "$(uname -s)" == "Darwin" ]]; then
    echo "机器：$(sysctl -n machdep.cpu.brand_string)，$(sysctl -n hw.ncpu) 核，$(( $(sysctl -n hw.memsize) / 1073741824 )) GiB 内存"
  fi
  if [[ "$(uname -s)" == "Darwin" ]]; then
    echo "宿主机平均负载（1、5、15 分钟）：$(sysctl -n vm.loadavg | tr -d '{}' | xargs)"
  fi
  echo "Go：$(go version | awk '{print $3}')"
  echo "Docker：$(docker version --format '{{.Server.Version}}' 2>/dev/null)，$(docker info --format '虚拟机 {{.NCPU}} 核、{{.MemTotal}} 字节内存，内核 {{.KernelVersion}}' 2>/dev/null)"
  echo "磁盘剩余：用户目录所在的盘 $(df -Pk "$HOME" | awk 'NR == 2 {printf "%d", $4 / 1048576}') GiB，仓库所在的盘 $(df -Pk "$ROOT" | awk 'NR == 2 {printf "%d", $4 / 1048576}') GiB"
  echo "每个节点容器的限制：CPU ${RWA_NODE_CPUS:-4} 核，内存 ${RWA_NODE_MEM:-4g}（默认值写在 deploy/docker-compose.yml 里）"
  echo "矩阵：轮数 ${ROUNDS}，固定到达率 $RATE 笔每秒，限速网络 ${NETEM}，测量窗口 $DURATION 秒，A 组和 B 组占比 ${AB_SHARE}，C 组占比 $C_SHARES"
  echo "固定到达率：$FIXED_LANES 条序列，预热 $FIXED_WARMUP 秒。不限速发送：$OPEN_LANES 条序列，预热 $OPEN_WARMUP 秒。最多排空 $DRAIN 秒"
  echo
} >> "$OUT/environment.txt"

parts_failed=0

# part <组别> <占比> <到达率> <序列条数> <预热秒数> <做到第几轮>
part() {
  BENCH_NAME="$NAME" BENCH_GROUPS="$1" BENCH_SHARES="$2" BENCH_RATES="$3" \
  BENCH_NETEMS="none $NETEM" BENCH_LANES="$4" BENCH_WARMUP="$5" BENCH_ROUNDS="$6" \
  BENCH_DURATION="$DURATION" BENCH_DRAIN="$DRAIN" BENCH_LOGS=1 \
    "$ROOT/scripts/bench.sh"
  local rc=$?
  if (( rc == 3 )); then
    printf '%s 宿主机太忙，矩阵停在第 %s 轮。之后用同样的参数再执行会接着跑\n' "$(date +%H:%M:%S)" "$round"
    exit 3
  fi
  if (( rc == 4 )); then
    printf '%s Docker 没有回应或磁盘空间不够，矩阵停在第 %s 轮。处理好之后用同样的参数再执行会接着跑\n' "$(date +%H:%M:%S)" "$round"
    exit 4
  fi
  (( rc == 0 )) || parts_failed=$((parts_failed + 1))
}

for round in $(seq 1 "$ROUNDS"); do
  printf '%s ===== 第 %s 轮，共 %s 轮 =====\n' "$(date +%H:%M:%S)" "$round" "$ROUNDS"
  part "A B" "$AB_SHARE" "$RATE" "$FIXED_LANES" "$FIXED_WARMUP" "$round"
  part "C"   "$C_SHARES" "$RATE" "$FIXED_LANES" "$FIXED_WARMUP" "$round"
  part "A B" "$AB_SHARE" 0       "$OPEN_LANES"  "$OPEN_WARMUP"  "$round"
  part "C"   "$C_SHARES" 0       "$OPEN_LANES"  "$OPEN_WARMUP"  "$round"
done

have="$(find "$OUT" -mindepth 2 -maxdepth 2 -name summary.json | wc -l | tr -d ' ')"
left="$(find "$OUT" -mindepth 1 -maxdepth 1 -type d -name '*.failed' | wc -l | tr -d ' ')"
aside="$(find "$OUT/_disturbed" -mindepth 2 -maxdepth 2 -name summary.json 2>/dev/null | wc -l | tr -d ' ')"
printf '%s 矩阵结束：有结果的运行 %s 次，留有失败记录的运行 %s 个，出过失败的批次 %s 个，因受干扰被替换的结果 %s 遍\n' \
  "$(date +%H:%M:%S)" "$have" "$left" "$parts_failed" "$aside"
(( parts_failed == 0 ))
