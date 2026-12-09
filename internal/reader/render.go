package reader

import (
	"errors"
	"okur/internal/pdf"
	"slices"
	"sync"
)

// source is a PDF worker as the renderer uses it.
type source interface {
	Render(pdf.Tile) ([]uint32, error)
	Text(page int) (pdf.Text, error)
	Glyphs(page int) ([]pdf.Glyph, error)
	Outline() ([]pdf.Entry, error)
}
type worker interface {
	source
	Close()
}

// start feeds the renderer from first at once, and from n-1 more workers as
// open starts them, in the background so the first frame does not wait. The
// returned stop ends rendering and closes every worker.
func (r *renderer) start(first worker, open func() (worker, error), n int, wake func()) (stop func()) {
	var mu sync.Mutex
	var running sync.WaitGroup
	var all []worker
	closed := false
	add := func(w worker) {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			w.Close()
			return
		}
		all = append(all, w)
		running.Add(1)
		go func() { defer running.Done(); r.run(w, wake) }()
	}
	add(first)
	for range n - 1 {
		go func() {
			if w, err := open(); err == nil {
				add(w)
			}
		}()
	}
	return func() {
		mu.Lock()
		closed = true
		mu.Unlock()
		r.stop()
		for _, w := range all {
			w.Close()
		}
		running.Wait()
	}
}

// renderer keeps the workers busy with the UI's latest plan, independently of
// display frames. Each plan replaces the previous one. A task in progress
// finishes, and its result is not requested again.
type renderer struct {
	mu      sync.Mutex
	wait    sync.Cond
	queue   []task
	running map[task]bool
	done    []result
	workers int
	stopped bool
}

func newRenderer() *renderer {
	r := &renderer{running: make(map[task]bool)}
	r.wait.L = &r.mu
	return r
}

// plan replaces the queue with tasks in priority order. It skips work that is
// running or finished but not yet collected by the UI.
func (r *renderer) plan(tasks []task) {
	r.mu.Lock()
	r.queue = r.queue[:0]
	for _, t := range tasks {
		if !r.running[t] && !r.finished(t) {
			r.queue = append(r.queue, t)
		}
	}
	r.mu.Unlock()
	r.wait.Broadcast()
}
func (r *renderer) finished(t task) bool {
	for _, d := range r.done {
		if d.task == t {
			return true
		}
	}
	return false
}

// take starts the most urgent task. Among the tasks the workers would start
// next anyway, it prefers one on page, which the worker has loaded.
func (r *renderer) take(page int32) (task, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.takeLocked(page)
}
func (r *renderer) takeLocked(page int32) (task, bool) {
	if len(r.queue) == 0 {
		return task{}, false
	}
	i := 0
	for j := range min(len(r.queue), max(1, r.workers)) {
		if r.queue[j].tile.Page == page {
			i = j
			break
		}
	}
	t := r.queue[i]
	r.queue = slices.Delete(r.queue, i, i+1)
	r.running[t] = true
	return t, true
}
func (r *renderer) finish(res result) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.finishLocked(res)
}
func (r *renderer) finishLocked(res result) {
	r.done = append(r.done, res)
	delete(r.running, res.task)
	var pageErr pdf.PageError
	if res.err != nil && !errors.As(res.err, &pageErr) {
		r.queue = nil // A worker is gone. The UI reports the error.
	}
}

// collect hands finished results to the UI.
func (r *renderer) collect() []result {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.done
	r.done = nil
	return d
}
func perform(src source, t task) result {
	res := result{task: t}
	switch {
	case t.outline:
		res.outline, res.err = src.Outline()
	case t.index:
		res.text.Glyphs, res.err = src.Glyphs(int(t.tile.Page))
	case t.text:
		res.text, res.err = src.Text(int(t.tile.Page))
	default:
		res.pixels, res.err = src.Render(t.tile)
	}
	return res
}

// run feeds one worker until stop, or until the worker fails.
func (r *renderer) run(src source, wake func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.workers++
	page := int32(-1)
	for !r.stopped {
		t, ok := r.takeLocked(page)
		if !ok {
			r.wait.Wait()
			continue
		}
		r.mu.Unlock()
		res := perform(src, t)
		r.mu.Lock()
		r.finishLocked(res)
		page = t.tile.Page
		r.mu.Unlock()
		wake()
		r.mu.Lock()
		var pageErr pdf.PageError
		if res.err != nil && !errors.As(res.err, &pageErr) {
			break
		}
	}
	r.workers--
}
func (r *renderer) stop() {
	r.mu.Lock()
	r.stopped = true
	r.mu.Unlock()
	r.wait.Broadcast()
}
