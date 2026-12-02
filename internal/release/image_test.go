package release

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type imageTransport func(*http.Request) (*http.Response, error)

func (fn imageTransport) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestConcurrentImageDownloadAndRepair(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	oldTag, oldSum, oldTransport := BaseTag, KernelSHA, http.DefaultTransport
	t.Cleanup(func() { BaseTag, KernelSHA, http.DefaultTransport = oldTag, oldSum, oldTransport })
	data := "kernel"
	BaseTag = "v1.0.0"
	KernelSHA = fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	var calls atomic.Int32
	http.DefaultTransport = imageTransport(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
	})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Go(func() {
			if _, err := Image("vmlinuz", ""); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	path, err := Image("vmlinuz", "")
	if err != nil || calls.Load() != 1 {
		t.Fatalf("warm cache made %d requests: %v", calls.Load(), err)
	}
	if err = os.WriteFile(path, []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = Image("vmlinuz", ""); err != nil || calls.Load() != 2 {
		t.Fatalf("cache repair made %d requests: %v", calls.Load(), err)
	}
}
