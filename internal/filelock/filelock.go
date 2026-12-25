// Package filelock 提供跨进程的文件锁。
//
// 钱包目录可能同时被几个钱包进程使用：两个终端、脚本里并行的命令、图形界面
// 加命令行。它们各自“先看有没有、再决定写什么”的步骤必须互相排斥。
//
// 锁加在一个专门的锁文件上，由操作系统管理：持有它的进程退出或者崩溃时自动
// 释放，不会留下需要人来清理的残留。锁文件本身从不删除，删掉它会让正在等的
// 进程和后来的进程锁住两个不同的文件。
//
// 同一个进程里两次 Lock 同一个路径也互相排斥。
package filelock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// ErrTimeout 表示等到期限锁仍被别的进程占着。
var ErrTimeout = errors.New("等待文件锁超时")

// pollGap 是两次尝试的间隔。
const pollGap = 20 * time.Millisecond

// Lock 取得 path 上的排他锁，最多等 wait。第一次没有拿到时调用一次 onWait
// （可以为空），让调用者告诉用户正在等什么。
//
// 返回的函数释放锁，只应调用一次。
func Lock(path string, wait time.Duration, onWait func()) (unlock func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for first := true; ; first = false {
		ok, err := tryLock(f)
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("锁定 %s: %w", path, err)
		}
		if ok {
			return func() {
				_ = unlockFile(f)
				_ = f.Close()
			}, nil
		}
		if first && onWait != nil {
			onWait()
		}
		if !time.Now().Before(deadline) {
			f.Close()
			return nil, ErrTimeout
		}
		time.Sleep(pollGap)
	}
}
