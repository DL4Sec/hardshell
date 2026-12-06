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

func TestPruneBaseImagesKeepsLatestTwo(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	oldTag, oldKernel, oldInitrd, oldTransport := BaseTag, KernelSHA, InitrdSHA, http.DefaultTransport
	t.Cleanup(func() { BaseTag, KernelSHA, InitrdSHA, http.DefaultTransport = oldTag, oldKernel, oldInitrd, oldTransport })

	blobs := map[string]string{}
	setRelease := func(tag, k, i string) (string, string) {
		BaseTag = tag
		KernelSHA = fmt.Sprintf("%x", sha256.Sum256([]byte(k)))
		InitrdSHA = fmt.Sprintf("%x", sha256.Sum256([]byte(i)))
		blobs[KernelSHA] = k
		blobs[InitrdSHA] = i
		return KernelSHA, InitrdSHA
	}
	http.DefaultTransport = imageTransport(func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "vmlinuz") {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(blobs[KernelSHA]))}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(blobs[InitrdSHA]))}, nil
	})

	k1, i1 := setRelease("v0.1.0", "k1", "i1")
	if _, err := Image("vmlinuz", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := Image("initramfs.cpio.gz", ""); err != nil {
		t.Fatal(err)
	}
	k2, i2 := setRelease("v0.2.0", "k2", "i2")
	if _, err := Image("vmlinuz", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := Image("initramfs.cpio.gz", ""); err != nil {
		t.Fatal(err)
	}
	k3, i3 := setRelease("v0.3.0", "k3", "i3")
	if _, err := Image("vmlinuz", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := Image("initramfs.cpio.gz", ""); err != nil {
		t.Fatal(err)
	}

	baseDir := home + "/.cache/hardshell/base"
	for _, pruned := range []string{k1, i1} {
		if _, err := os.Stat(baseDir + "/" + pruned); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be pruned, err=%v", pruned, err)
		}
	}
	for _, kept := range []string{k2, i2, k3, i3} {
		if _, err := os.Stat(baseDir + "/" + kept); err != nil {
			t.Fatalf("expected %s to be kept: %v", kept, err)
		}
	}
}
