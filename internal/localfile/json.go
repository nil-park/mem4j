package localfile

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

func WriteJSONAtomic(path, tmpPattern string, v any) error {
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, tmpPattern)
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := RenameWithRetry(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func RenameWithRetry(src, dst string) error {
	var err error
	for i, delay := range []time.Duration{0, 5 * time.Millisecond, 15 * time.Millisecond} {
		if i > 0 {
			time.Sleep(delay)
		}
		if err = os.Rename(src, dst); err == nil {
			return nil
		}
	}
	return err
}
