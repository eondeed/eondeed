# 节点镜像。rwad 在宿主机上交叉编译好再拷进来（见 scripts/m3_e2e.sh），
# 镜像里不装 Go 工具链。iptables 和 iproute2 用于故障注入和网络仿真：
# 在容器里丢弃某些节点的包来制造分区，用 tc netem 限速和加延迟。
FROM alpine:3.20
RUN apk add --no-cache iptables iproute2
COPY rwad /usr/local/bin/rwad
ENTRYPOINT ["/usr/local/bin/rwad"]
