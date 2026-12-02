package session

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestProgressNonTTY(t *testing.T) {
	var buf bytes.Buffer
	p := NewProgress(&buf, false, false)
	p.Step("Checking guest image")
	p.Step("Booting micro-VM")
	p.Fail()
	p.Finish()

	out := buf.String()
	if strings.Contains(out, "\x1b") {
		t.Fatalf("non-TTY output must not contain ANSI escapes: %q", out)
	}
	for _, want := range []string{
		"[agentbox] Checking guest image...\n",
		"[agentbox] Booting micro-VM...\n",
		"[agentbox] Booting micro-VM failed after ",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %q", want, out)
		}
	}
}

func TestProgressTTY(t *testing.T) {
	var buf bytes.Buffer
	p := NewProgress(&buf, true, false)
	p.Step("Checking guest image")
	p.Step("Booting micro-VM")
	p.Complete("Started claude")
	p.Step("Launching claude")
	p.Fail()
	p.Finish()

	out := buf.String()
	if !strings.Contains(out, "✓") || !strings.Contains(out, "✗") {
		t.Fatalf("expected ✓ and ✗ marks in %q", out)
	}
	if !strings.Contains(out, "Started claude") {
		t.Fatalf("expected final summary in %q", out)
	}
	if strings.Contains(strings.ReplaceAll(out, "\r\n", ""), "\n") {
		t.Fatalf("TTY output must use \\r\\n line endings for raw mode: %q", out)
	}
	if !strings.HasSuffix(out, "\x1b[?25h") {
		t.Fatalf("Finish must restore the cursor: %q", out)
	}
}

func TestProgressQuiet(t *testing.T) {
	var buf bytes.Buffer
	p := NewProgress(&buf, true, true)
	p.Step("Booting micro-VM")
	p.Done()
	p.Finish()
	if buf.Len() != 0 {
		t.Fatalf("quiet mode must emit nothing, got %q", buf.String())
	}
	p.Logf("warning: x")
	if !strings.Contains(buf.String(), "warning: x") {
		t.Fatalf("Logf must print even when quiet, got %q", buf.String())
	}
}

func TestFirstWriteHook(t *testing.T) {
	var buf bytes.Buffer
	calls := 0
	w := FirstWriteHook(&buf, func() {
		calls++
		buf.WriteString("[hook]")
	})
	_, _ = w.Write(nil)
	_, _ = w.Write([]byte("a"))
	_, _ = w.Write([]byte("b"))
	if calls != 1 {
		t.Fatalf("hook ran %d times, want 1", calls)
	}
	if got := buf.String(); got != "[hook]ab" {
		t.Fatalf("hook must run before the first byte, got %q", got)
	}
}

func TestProgressUpdateAndWithPaused(t *testing.T) {
	var buf bytes.Buffer
	p := NewProgress(&buf, true, false)
	p.Step("Syncing host agents")
	p.Update("Downloading claude 2.1.0 (50%)")
	p.WithPaused(func() {
		buf.WriteString("[prompt]")
	})
	p.Done()
	p.Finish()

	out := buf.String()
	if !strings.Contains(out, "Downloading claude 2.1.0 (50%)") {
		t.Fatalf("expected updated label in %q", out)
	}
	if !strings.Contains(out, "\x1b[?25h[prompt]\x1b[?25l") {
		t.Fatalf("expected cursor restore/hide around WithPaused in %q", out)
	}
}

func TestProgressUpdateResetsTimerPerPhase(t *testing.T) {
	var buf bytes.Buffer
	p := NewProgress(&buf, true, false)
	p.Step("Initializing AgentBox")
	p.mu.Lock()
	p.start = time.Now().Add(-2 * time.Second)
	p.totalStart = p.start
	p.mu.Unlock()

	p.Update("Downloading claude 2.1.0")
	p.mu.Lock()
	afterNewPhase := time.Since(p.start)
	p.start = time.Now().Add(-500 * time.Millisecond)
	p.mu.Unlock()
	if afterNewPhase > 100*time.Millisecond {
		t.Fatalf("expected step timer reset on new phase, got %v", afterNewPhase)
	}

	p.Update("Downloading claude 2.1.0 (50% · 10.0/20.0 MB)")
	p.mu.Lock()
	duringSamePhase := time.Since(p.start)
	p.mu.Unlock()
	if duringSamePhase < 400*time.Millisecond {
		t.Fatalf("expected step timer preserved within same phase, got %v", duringSamePhase)
	}

	p.Complete("Initialized AgentBox")
	p.Finish()
	if !strings.Contains(buf.String(), "2.") {
		t.Fatalf("expected total time (~2s) in Complete output: %q", buf.String())
	}
}
