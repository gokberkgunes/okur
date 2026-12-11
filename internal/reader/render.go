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

// restarts is how many times a worker that dies is replaced in its slot.
const restarts = 3

// start feeds the renderer from first at once, and from n-1 more workers as
// open starts them, in the background so the first frame does not wait. A
// worker that dies is closed and another opened in its place, up to
// restarts times; the UI hears of it only when no worker is left. The
// returned stop ends rendering and closes every worker.
func (r *renderer) start(first worker, open func() (worker, error), n int, wake func()) (stop func()) {
	var mu sync.Mutex
	var running sync.WaitGroup
	all := map[worker]bool{}
	closed := false
	// keep holds w for stop to close; false once stopping.
	keep := func(w worker) bool {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return false
		}
		all[w] = true
		return true
	}
	// slot runs w and, as each dies, the worker opened in its place.
	slot := func(w worker) {
		defer running.Done()
		for tries := 0; ; tries++ {
			err := r.run(w, wake)
			if err == nil {
				return // stopped: stop closes w
			}
			mu.Lock()
			delete(all, w)
			mu.Unlock()
			w.Close()
			var next worker
			if tries < restarts {
				next, _ = open()
			}
			if next == nil {
				r.gone(err, wake)
				return
			}
			if !keep(next) {
				next.Close()
				r.gone(nil, wake)
				return
			}
			w = next
		}
	}
	add := func(w worker) {
		if !keep(w) {
			w.Close()
			return
		}
		r.mu.Lock()
		r.slots++
		r.mu.Unlock()
		running.Add(1)
		go slot(w)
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
		mu.Lock()
		for w := range all {
			w.Close()
		}
		mu.Unlock()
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
	workers int          // workers taking tasks
	slots   int          // workers, and their places while a new one opens
	tries   map[task]int // the workers each task has killed
	stopped bool
}

func newRenderer() *renderer {
	r := &renderer{running: make(map[task]bool), tries: make(map[task]int)}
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
	// Close the gap from the front: only the few tasks before i move.
	t := r.queue[i]
	copy(r.queue[1:i+1], r.queue[:i])
	r.queue = r.queue[1:]
	r.running[t] = true
	return t, true
}
func (r *renderer) finish(res result) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.finishLocked(res)
}
func (r *renderer) finishLocked(res result) {
	delete(r.running, res.task)
	var pageErr pdf.PageError
	if res.err != nil && !errors.As(res.err, &pageErr) {
		// The worker died on this task. Another tries it first; a task that
		// kills two is its page's failure, shown as such.
		r.tries[res.task]++
		if r.tries[res.task] < 2 {
			r.queue = slices.Insert(r.queue, 0, res.task)
			r.wait.Broadcast()
			return
		}
		res.err = pdf.PageError("a worker died on this page twice: " + res.err.Error())
	}
	r.done = append(r.done, res)
}

// gone ends a worker's slot. With none left, the UI hears why: err, the
// last worker's failure, or nil when stopping.
func (r *renderer) gone(err error, wake func()) {
	r.mu.Lock()
	r.slots--
	last := r.slots == 0 && !r.stopped && err != nil
	if last {
		r.done = append(r.done, result{err: err})
	}
	r.mu.Unlock()
	if last {
		wake()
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
// run gives src tasks until the renderer stops, or src dies: then it
// returns why.
func (r *renderer) run(src source, wake func()) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.workers++
	defer func() { r.workers-- }()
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
		// Closing a worker to stop fails its task: that is no death.
		var pageErr pdf.PageError
		if res.err != nil && !errors.As(res.err, &pageErr) && !r.stopped {
			return res.err
		}
	}
	return nil
}
func (r *renderer) stop() {
	r.mu.Lock()
	r.stopped = true
	r.mu.Unlock()
	r.wait.Broadcast()
}
