package main

import (
	"errors"
	"flag"
	"os"

	"eondeed/internal/walletapp"
)

// serve 让图形钱包通过标准输入输出驱动本进程。协议见 internal/walletapp/serve.go。
//
// 口令随请求传入，只用来解开密钥文件；解开的私钥留在本进程的内存里，
// 上锁、闲置超时或进程退出时丢弃。
func (a *app) serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	stdio := fs.Bool("stdio", false, "在标准输入输出上提供服务")
	_ = fs.Parse(args)
	if !*stdio {
		return errors.New("用法: rwa serve --stdio")
	}
	svc, err := walletapp.Open(a.home, a.rpcURL)
	if err != nil {
		return err
	}
	return walletapp.Serve(svc, os.Stdin, os.Stdout)
}
