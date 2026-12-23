package localfile

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"time"
)

func WithLock(path string, maxWait, staleAge time.Duration, fn func() error) error {
	return WithLockContext(context.Background(), path, maxWait, staleAge, fn)
}

func WithLockContext(ctx context.Context, path string, maxWait, staleAge time.Duration, fn func() error) error {
	if path == "" {
		return fn()
	}
	unlock, err := AcquireLockContext(ctx, path, maxWait, staleAge)
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}

func AcquireLock(path string, maxWait, staleAge time.Duration) (func(), error) {
	return AcquireLockContext(context.Background(), path, maxWait, staleAge)
}

func AcquireLockContext(ctx context.Context, path string, maxWait, staleAge time.Duration) (func(), error) {
	lockPath := path + ".lock"
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, fmt.Errorf("create lock dir: %w", err)
	}
	deadline := time.Now().Add(maxWait)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
			_ = f.Close()
			return func() { _ = os.Remove(lockPath) }, nil
		}
		if !errors.Is(err, os.ErrExist) && !errors.Is(err, os.ErrPermission) {
			return nil, fmt.Errorf("create lock %s: %w", lockPath, err)
		}
		if removeStaleLock(lockPath, staleAge) {
			continue
		}
		if !time.Now().Before(deadline) {
			if errors.Is(err, os.ErrPermission) {
				return nil, fmt.Errorf("timed out waiting for lock %s: %w", lockPath, err)
			}
			return nil, fmt.Errorf("timed out waiting for lock %s", lockPath)
		}
		sleep := 10*time.Millisecond + time.Duration(rand.IntN(25))*time.Millisecond
		if rem := time.Until(deadline); rem < sleep {
			sleep = rem
		}
		if sleep > 0 {
			timer := time.NewTimer(sleep)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
	}
}

func removeStaleLock(lockPath string, staleAge time.Duration) bool {
	if staleAge <= 0 {
		return false
	}
	info, err := os.Stat(lockPath)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	if time.Since(info.ModTime()) < staleAge {
		return false
	}
	return os.Remove(lockPath) == nil
}
