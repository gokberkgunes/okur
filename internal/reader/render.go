package reader

import (
	"context"
	"errors"
	"okur/internal/pdf"
	"slices"
	"sync"
)

// source is a PDF worker as the renderer uses it.
type source interface {
	Render(pdf.Tile) ([]uint32, error)
	Text(page int) (pdf.Text, error)
	Search(page int) (pdf.Text, error)
	Outline() ([]pdf.Entry, error)
}
type worker interface {
	source
	Kill()  // fails the call under way, from any goroutine
	Close() // kills it and waits for its end
}

// restarts is how many times a worker that dies is replaced in its slot.
const restarts = 3

// start feeds the renderer from first at once, and from n-1 more workers as
// open starts them, in the background so the first frame does not wait. A
// worker that dies is closed and another opened in its place, up to
// restarts times; the UI hears of it only when no worker is left, nor one
// still opening. The returned stop ends rendering, cancels the opens and
// kills the workers; it returns once all are closed, so the document's file
// may be closed then.
func (r *renderer) start(first worker, open func(context.Context) (worker, error), n int, wake func()) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	var running sync.WaitGroup
	running.Add(n)
	r.mu.Lock()
	r.slots = n
	r.mu.Unlock()
	// slot runs w and, as each dies, the worker opened in its place. It alone
	// closes them; stop only kills.
	slot := func(w worker) {
		for tries := 0; ; tries++ {
			release := context.AfterFunc(ctx, w.Kill)
			err := r.run(w, wake)
			release()
			w.Close()
			if err == nil || tries == restarts {
				r.gone(err, wake)
				return
			}
			// Only the error tells: a nil client in next is not a nil worker.
			next, openErr := open(ctx)
			if openErr != nil {
				r.gone(err, wake)
				return
			}
			w = next
		}
	}
	go func() {
		defer running.Done()
		slot(first)
	}()
	for range n - 1 {
		go func() {
			defer running.Done()
			w, err := open(ctx)
			if err != nil {
				r.gone(err, wake)
				return
			}
			slot(w)
		}()
	}
	return func() {
		r.stop() // first: a worker killed after it is no death
		cancel()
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
	slots   int          // workers, and the places of those opening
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

// withdraw takes the tasks drop picks out of the queue.
func (r *renderer) withdraw(drop func(task) bool) {
	r.mu.Lock()
	r.queue = slices.DeleteFunc(r.queue, drop)
	r.mu.Unlock()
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

// finishLocked keeps a result for the UI. It reports whether the UI must be
// woken: for the first result since it collected. It takes all there are at
// once, after it is woken, so those that follow need no wake of their own.
func (r *renderer) finishLocked(res result) (first bool) {
	delete(r.running, res.task)
	var pageErr pdf.PageError
	if res.err != nil && !errors.As(res.err, &pageErr) {
		// The worker died on this task. Another tries it first; a task that
		// kills two is its page's failure, shown as such.
		r.tries[res.task]++
		if r.tries[res.task] < 2 {
			r.queue = slices.Insert(r.queue, 0, res.task)
			r.wait.Broadcast()
			return false
		}
		res.err = pdf.PageError("a worker died on this page twice: " + res.err.Error())
	}
	r.done = append(r.done, res)
	return len(r.done) == 1
}

// gone ends a worker's slot. With none left, the UI hears why: err, the
// last failure, or nil when stopping.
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
		res.text, res.err = src.Search(int(t.tile.Page))
	case t.text:
		res.text, res.err = src.Text(int(t.tile.Page))
	default:
		res.pixels, res.err = src.Render(t.tile)
	}
	return res
}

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
		first := r.finishLocked(res)
		page = t.tile.Page
		if first {
			r.mu.Unlock()
			wake()
			r.mu.Lock()
		}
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
