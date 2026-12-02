package session

import (
	"fmt"
	"io"
	"sync"
	"time"
)

const progressLabelWidth = 28

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// Progress renders the startup checklist on stderr. On a TTY the active step has a
// spinner and finished steps show ✓/✗ with elapsed time; otherwise each step is a
// plain "[agentbox] <label>..." line. Lines end in \r\n so they render in raw mode.
type Progress struct {
	mu       sync.Mutex
	out      io.Writer
	tty      bool
	quiet    bool
	label    string
	start    time.Time
	active   bool
	paused   bool
	frame    int
	ticking  bool
	finished bool
}

func NewProgress(out io.Writer, tty, quiet bool) *Progress {
	return &Progress{out: out, tty: tty, quiet: quiet}
}

// Step marks any active step done and starts a new one.
func (p *Progress) Step(label string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.quiet || p.finished {
		return
	}
	p.finalizeLocked(true)
	p.label = label
	p.start = time.Now()
	p.active = true
	p.frame = 0
	if !p.tty {
		fmt.Fprintf(p.out, "[agentbox] %s...\n", label)
		return
	}
	if !p.ticking {
		p.ticking = true
		fmt.Fprint(p.out, "\x1b[?25l")
		go p.tick()
	}
	p.drawLocked()
}

func (p *Progress) Done() { p.mu.Lock(); p.finalizeLocked(true); p.mu.Unlock() }
func (p *Progress) Fail() { p.mu.Lock(); p.finalizeLocked(false); p.mu.Unlock() }

// Update changes the active step label without restarting its timer.
func (p *Progress) Update(label string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.quiet || p.finished || !p.active {
		return
	}
	p.label = label
	if p.tty && !p.paused {
		p.drawLocked()
	}
}

// WithPaused temporarily clears the spinner and restores the cursor while fn runs,
// allowing interactive prompts on stderr without colliding with the ticker.
func (p *Progress) WithPaused(fn func()) {
	p.mu.Lock()
	if p.finished || !p.active || !p.tty || p.quiet {
		p.mu.Unlock()
		fn()
		return
	}
	p.paused = true
	fmt.Fprint(p.out, "\r\x1b[2K\x1b[?25h")
	p.mu.Unlock()

	defer func() {
		p.mu.Lock()
		p.paused = false
		if p.active && !p.finished {
			fmt.Fprint(p.out, "\x1b[?25l")
			p.drawLocked()
		}
		p.mu.Unlock()
	}()

	fn()
}

// Logf prints a message (always, even when quiet) without corrupting the spinner line.
func (p *Progress) Logf(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	msg := fmt.Sprintf(format, args...)
	if !p.tty {
		fmt.Fprintln(p.out, msg)
		return
	}
	fmt.Fprintf(p.out, "\r\x1b[2K%s\r\n", msg)
	if p.active && !p.finished && !p.paused {
		p.drawLocked()
	}
}

// Finish stops the spinner and restores the cursor. An unfinished step is erased.
func (p *Progress) Finish() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.finished {
		return
	}
	p.finished = true
	if p.tty && p.active {
		fmt.Fprint(p.out, "\r\x1b[2K")
	}
	p.active = false
	if p.ticking {
		fmt.Fprint(p.out, "\x1b[?25h")
	}
}

func (p *Progress) tick() {
	t := time.NewTicker(80 * time.Millisecond)
	defer t.Stop()
	for range t.C {
		p.mu.Lock()
		if p.finished {
			p.mu.Unlock()
			return
		}
		if p.active && !p.paused {
			p.frame++
			p.drawLocked()
		}
		p.mu.Unlock()
	}
}

func (p *Progress) drawLocked() {
	fmt.Fprintf(p.out, "\r\x1b[2K\x1b[36m%s\x1b[0m %s...", spinnerFrames[p.frame%len(spinnerFrames)], p.label)
}

func (p *Progress) finalizeLocked(ok bool) {
	if !p.active || p.finished {
		return
	}
	p.active = false
	elapsed := formatElapsed(time.Since(p.start))
	if !p.tty {
		if !ok {
			fmt.Fprintf(p.out, "[agentbox] %s failed after %s\n", p.label, elapsed)
		}
		return
	}
	mark := "\x1b[32m✓\x1b[0m"
	if !ok {
		mark = "\x1b[31m✗\x1b[0m"
	}
	fmt.Fprintf(p.out, "\r\x1b[2K%s %-*s \x1b[2m%6s\x1b[0m\r\n", mark, progressLabelWidth, p.label, elapsed)
}

func formatElapsed(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

// FirstWriteHook returns a writer that runs fn once, synchronously, before the
// first non-empty write is forwarded to w.
func FirstWriteHook(w io.Writer, fn func()) io.Writer {
	return &firstWriteWriter{w: w, fn: fn}
}

type firstWriteWriter struct {
	w    io.Writer
	fn   func()
	once sync.Once
}

func (f *firstWriteWriter) Write(b []byte) (int, error) {
	if len(b) > 0 {
		f.once.Do(f.fn)
	}
	return f.w.Write(b)
}