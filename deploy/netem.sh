#!/bin/sh
# 在节点容器里执行：对发往其他节点的流量限速并加延迟。RPC 不受影响。
#
#   netem.sh apply <带宽> <单向延迟> <对端 IP>...   例如 apply 20mbit 50ms 10.77.0.11 10.77.0.12
#   netem.sh clear
#   netem.sh show
#
# 做法：网卡出口挂一个三个频道的优先级队列，默认流量都走第一个频道；发往
# 其他节点的包由过滤器引到第三个频道，那里挂 netem。限的是本节点发出去的
# 总带宽，各对端共用。两个节点之间一来一回各经过一次，往返延迟是单向的两倍。
#
# 宿主机上这样调用（容器需要 NET_ADMIN 权限）：
#   docker exec -i <容器> sh -s -- apply 20mbit 50ms 10.77.0.11 < deploy/netem.sh
set -eu

DEV=eth0
cmd="${1:-}"
case "$cmd" in
apply)
  [ "$#" -ge 4 ] || { echo "用法: netem.sh apply <带宽> <单向延迟> <对端 IP>..." >&2; exit 2; }
  rate="$2"
  delay="$3"
  shift 3
  tc qdisc del dev "$DEV" root 2>/dev/null || true
  tc qdisc add dev "$DEV" root handle 1: prio bands 3 priomap 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0
  tc qdisc add dev "$DEV" parent 1:3 handle 30: netem delay "$delay" rate "$rate"
  for ip in "$@"; do
    tc filter add dev "$DEV" parent 1: protocol ip prio 1 u32 match ip dst "$ip/32" flowid 1:3
  done
  ;;
clear)
  tc qdisc del dev "$DEV" root 2>/dev/null || true
  ;;
show)
  tc -s qdisc show dev "$DEV"
  ;;
*)
  echo "用法: netem.sh apply <带宽> <单向延迟> <对端 IP>... | clear | show" >&2
  exit 2
  ;;
esac
