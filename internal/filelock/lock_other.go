//go:build !unix && !windows

package filelock

import (
	"errors"
	"os"
)

func tryLock(*os.File) (bool, error) { return false, errors.New("这个平台上没有文件锁") }

func unlockFile(*os.File) error { return nil }
