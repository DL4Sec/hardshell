// Package provision prepares verified host-side assets for guest sessions.
package provision

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

var client = &http.Client{Timeout: 10 * time.Minute}

func Cache() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".cache", "hardshell"), err
}

func Lock(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

func Verified(path, digest string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return err == nil && hex.EncodeToString(h.Sum(nil)) == digest
}

// Download commits a file only after its complete contents match the supplied digest.
func Download(url, path string, h hash.Hash, digest string, mode os.FileMode) error {
	return DownloadWithProgress(url, path, h, digest, mode, nil)
}

// DownloadWithProgress behaves like Download and periodically reports bytes written
// and total Content-Length (or -1 if unknown) when onProgress is non-nil.
func DownloadWithProgress(url, path string, h hash.Hash, digest string, mode os.FileMode, onProgress func(written, total int64)) error {
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()

	dst := io.MultiWriter(f, h)
	if onProgress != nil {
		dst = io.MultiWriter(dst, &progressTracker{total: resp.ContentLength, onProgress: onProgress})
	}
	if _, err = io.Copy(dst, resp.Body); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != digest {
		return fmt.Errorf("integrity check failed for %s", url)
	}
	if err = f.Chmod(mode); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// FormatDownload formats a concise progress label for an in-flight download.
func FormatDownload(prefix string, written, total int64) string {
	if total > 0 {
		pct := min(written*100/total, 100)
		return fmt.Sprintf("%s (%d%% · %.1f/%.1f MB)", prefix, pct, float64(written)/(1<<20), float64(total)/(1<<20))
	}
	if written > 0 {
		return fmt.Sprintf("%s (%.1f MB)", prefix, float64(written)/(1<<20))
	}
	return prefix
}

type progressTracker struct {
	written    int64
	total      int64
	lastReport time.Time
	onProgress func(written, total int64)
}

func (p *progressTracker) Write(b []byte) (int, error) {
	n := len(b)
	p.written += int64(n)
	now := time.Now()
	if p.lastReport.IsZero() || now.Sub(p.lastReport) >= 100*time.Millisecond || (p.total > 0 && p.written >= p.total) {
		p.lastReport = now
		p.onProgress(p.written, p.total)
	}
	return n, nil
}
