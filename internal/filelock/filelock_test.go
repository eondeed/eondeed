package filelock

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLockExcludes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "a.lock")
	unlock, err := Lock(path, time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	waited := false
	start := time.Now()
	if _, err := Lock(path, 100*time.Millisecond, func() { waited = true }); !errors.Is(err, ErrTimeout) {
		t.Fatalf("锁被占着时应当超时，实际 %v", err)
	}
	if !waited || time.Since(start) < 100*time.Millisecond {
		t.Fatalf("应当等满期限并且通知过调用者：通知=%t，等了 %s", waited, time.Since(start))
	}
	unlock()
	again, err := Lock(path, time.Second, func() { t.Error("锁已经放开，不应当再等") })
	if err != nil {
		t.Fatal(err)
	}
	again()
}

// 许多协程抢同一把锁，任何时刻只有一个在里面。
func TestLockSerializes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.lock")
	var inside, max, total atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unlock, err := Lock(path, 10*time.Second, nil)
			if err != nil {
				t.Error(err)
				return
			}
			if n := inside.Add(1); n > max.Load() {
				max.Store(n)
			}
			time.Sleep(time.Millisecond)
			inside.Add(-1)
			total.Add(1)
			unlock()
		}()
	}
	wg.Wait()
	if max.Load() != 1 || total.Load() != 16 {
		t.Fatalf("同时在锁里的最多有 %d 个，共完成 %d 个", max.Load(), total.Load())
	}
}

// 持有锁的进程被杀掉，锁由操作系统放开。
func TestLockReleasedWhenHolderDies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.lock")
	if os.Getenv("FILELOCK_HOLD") != "" {
		if _, err := Lock(os.Getenv("FILELOCK_HOLD"), time.Second, nil); err != nil {
			os.Exit(3)
		}
		os.Stdout.WriteString("locked\n")
		time.Sleep(time.Minute)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockReleasedWhenHolderDies$")
	cmd.Env = append(os.Environ(), "FILELOCK_HOLD="+path)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 7)
	if _, err := out.Read(buf); err != nil || string(buf) != "locked\n" {
		t.Fatalf("子进程没有拿到锁: %q %v", buf, err)
	}
	if _, err := Lock(path, 50*time.Millisecond, nil); !errors.Is(err, ErrTimeout) {
		t.Fatalf("子进程持有锁时应当拿不到，实际 %v", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	unlock, err := Lock(path, 5*time.Second, nil)
	if err != nil {
		t.Fatalf("持有锁的进程被杀掉之后应当能拿到锁，实际 %v", err)
	}
	unlock()
}
