package session

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

const progressLabelWidth = 28

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// Progress renders startup and maintenance progress on stderr. On a TTY each step
// overrides the previous one in place with a spinner and elapsed time, and Complete
// or Fail writes the final ✓/✗ summary line with total elapsed time; non-TTY mode
// emits plain "• <label>..." lines. Lines end in \r\n for raw mode.
type Progress struct {
	mu         sync.Mutex
	out        io.Writer
	tty        bool
	quiet      bool
	label      string
	start      time.Time
	totalStart time.Time
	active     bool
	paused     bool
	frame      int
	ticking    bool
	finished   bool
}

func NewProgress(out io.Writer, tty, quiet bool) *Progress {
	return &Progress{out: out, tty: tty, quiet: quiet}
}

// Step transitions to a new step, overriding any active step in place on a TTY.
func (p *Progress) Step(label string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.quiet || p.finished {
		return
	}
	now := time.Now()
	if p.totalStart.IsZero() {
		p.totalStart = now
	}
	p.label = label
	p.start = now
	p.active = true
	p.frame = 0
	if !p.tty {
		fmt.Fprintf(p.out, "• %s...\n", label)
		return
	}
	if !p.ticking {
		p.ticking = true
		fmt.Fprint(p.out, "\x1b[?25l")
		go p.tick()
	}
	p.drawLocked()
}

// Done stops the active spinner without printing a final summary line.
func (p *Progress) Done() {
	p.mu.Lock()
	if p.active && !p.finished {
		p.active = false
	}
	p.mu.Unlock()
}

// Complete overrides the active line with a ✓ summary and total elapsed time.
func (p *Progress) Complete(summary string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.quiet || p.finished {
		return
	}
	p.active = false
	if summary == "" {
		summary = p.label
	}
	start := p.totalStart
	if start.IsZero() {
		start = time.Now()
	}
	elapsed := formatElapsed(time.Since(start))
	if !p.tty {
		fmt.Fprintf(p.out, "✓ %s (%s)\n", summary, elapsed)
		return
	}
	fmt.Fprintf(p.out, "\r\x1b[2K\x1b[32m✓\x1b[0m %-*s \x1b[2m%6s\x1b[0m\r\n", progressLabelWidth, summary, elapsed)
}

func (p *Progress) Fail() { p.mu.Lock(); p.finalizeLocked(false); p.mu.Unlock() }

// Update changes the active step label without finalizing the line. When the
// base phase (ignoring any " (...)" progress suffix) changes, the step timer
// resets while totalStart is preserved for Complete.
func (p *Progress) Update(label string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.quiet || p.finished || !p.active {
		return
	}
	if stepPhase(label) != stepPhase(p.label) {
		p.start = time.Now()
		p.frame = 0
	}
	p.label = label
	if p.tty && !p.paused {
		p.drawLocked()
	}
}

func stepPhase(label string) string {
	if i := strings.Index(label, " ("); i >= 0 {
		return label[:i]
	}
	return label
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
	elapsed := formatElapsed(time.Since(p.start))
	fmt.Fprintf(p.out, "\r\x1b[2K\x1b[36m%s\x1b[0m %-*s \x1b[2m%6s\x1b[0m", spinnerFrames[p.frame%len(spinnerFrames)], progressLabelWidth, p.label, elapsed)
}

func (p *Progress) finalizeLocked(ok bool) {
	if !p.active || p.finished {
		return
	}
	p.active = false
	elapsed := formatElapsed(time.Since(p.start))
	if !p.tty {
		if !ok {
			fmt.Fprintf(p.out, "✗ %s failed after %s\n", p.label, elapsed)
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

// ErrorLine formats a CLI error line with a ✗ icon (colored red on a TTY).
func ErrorLine(tty bool, format string, args ...any) string {
	msg := fmt.Sprintf(format, args...)
	if tty {
		return "\x1b[31m✗\x1b[0m " + msg
	}
	return "✗ " + msg
}

// WarnLine formats a CLI warning line with a ⚠ icon (colored yellow on a TTY).
func WarnLine(tty bool, format string, args ...any) string {
	msg := fmt.Sprintf(format, args...)
	if tty {
		return "\x1b[33m⚠\x1b[0m " + msg
	}
	return "⚠ " + msg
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