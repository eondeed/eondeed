// rwabench 是实验工具：测量各算法的耗时和长度，生成预签名的仓单负载，
// 按给定的到达率把负载发给节点并采集指标。
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "crypto":
		err = runCrypto(os.Args[2:])
	case "gen":
		err = runGen(os.Args[2:])
	case "run":
		err = runRun(os.Args[2:])
	case "-h", "--help", "help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "未知子命令 %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `用法: rwabench <子命令> [参数]

子命令:
  crypto    测量密钥生成、签名、验签、封装和解封的耗时与长度，输出 CSV
  gen       生成预签名的仓单负载
  run       把负载按给定的到达率发给节点，采集确认时间、区块长度和节点资源用量

用 "rwabench <子命令> -h" 查看参数。
`)
}
