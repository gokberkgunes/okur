package reader

import (
	"encoding/json"
	"errors"
	"fmt"
	"okur/internal/config"
	"okur/internal/pdf"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

// unsyncable is a directory that takes files but cannot be
// opened, so cannot be synced: every save there is an unsyncedError.
func unsyncable(t *testing.T) string {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("root opens any directory")
	}
	dir := t.TempDir()
	chmod(t, dir, 0300)
	return dir
}

// chmod changes dir's mode until the test ends.
func chmod(t *testing.T, dir string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0700) })
}

// A save that fails before the rename leaves the old record and no
// temporary file; one that fails after it is published.
func TestSaveFailures(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes to any directory")
	}
	// Each fails the save from inside the edit, after the record is loaded.
	for _, c := range []struct {
		name      string
		fail      func(t *testing.T, s Store)
		published bool
	}{
		{"create", func(t *testing.T, s Store) { chmod(t, filepath.Dir(s.file), 0500) }, false},
		{"write", func(t *testing.T, s Store) {
			var old syscall.Rlimit
			if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
				t.Fatal(err)
			}
			// Room for go test's own log, which this limits too, not for the
			// record.
			t.Cleanup(func() { syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old) })
			if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 1 << 20, Max: old.Max}); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"rename", func(t *testing.T, s Store) {
			// A directory in the record's place: no file replaces it.
			if err := os.Rename(s.file, s.file+".old"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(s.file, 0700); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"sync", func(t *testing.T, s Store) { chmod(t, filepath.Dir(s.file), 0300) }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			s := Store{file: filepath.Join(dir, "a.json"), path: "/a.pdf"}
			if _, err := s.Save(Place{Page: 1}, nil); err != nil {
				t.Fatal(err)
			}
			var got Record
			var err error
			t.Run("save", func(t *testing.T) { // its end undoes the failure
				got, err = s.Save(Place{Page: 2}, func(r *Record) {
					r.Highlights = []Mark{{ID: "new", Text: strings.Repeat("a", 2<<20)}}
					c.fail(t, s)
				})
			})
			if err == nil || published(err) != c.published {
				t.Fatalf("published %v: %v", published(err), err)
			}
			if c.name == "rename" {
				os.Remove(s.file)
				os.Rename(s.file+".old", s.file)
			}
			r, e := s.load()
			if e != nil {
				t.Fatal(e)
			}
			if c.published {
				if !reflect.DeepEqual(r, got) || r.Place.Page != 2 {
					t.Fatalf("stored %+v, returned %+v", r, got)
				}
			} else if r.Place.Page != 1 || len(r.Highlights) != 0 {
				t.Fatalf("a failed save stored %+v", r)
			}
			if left, _ := filepath.Glob(filepath.Join(dir, ".record-*")); len(left) != 0 {
				t.Fatalf("left behind %v", left)
			}
		})
	}
}

// A place that could not be saved is saved later, though the view has not
// moved: not at every event meanwhile, and the status line says so once.
func TestPlaceSaveRetries(t *testing.T) {
	a := markApp(t)
	dir := filepath.Join(t.TempDir(), "gone")
	a.store = Store{file: filepath.Join(dir, "a.json")}
	wake := func() {}
	t0 := time.Now()
	at := func(d time.Duration) { a.savePlace(t0.Add(d), wake) }
	at(0)
	a.l.scroll = a.l.tops[2]
	at(time.Second)
	at(time.Second + saveDelay)
	if !strings.HasPrefix(a.msg, "Place not saved: ") || a.seen == a.saved {
		t.Fatalf("no failure: %q", a.msg)
	}
	if !a.saveTimer.Stop() {
		t.Fatal("no wake to try again")
	}
	// Another failure keeps the message the reader has seen since.
	a.msg = "other"
	at(time.Second + 2*saveDelay)
	if a.msg != "other" || !a.saveTimer.Stop() {
		t.Fatalf("second failure: %q", a.msg)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	a.msg = a.saveErr
	at(3 * saveDelay) // an event before the delay is up
	if _, err := os.Stat(a.store.file); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("tried again at once")
	}
	at(time.Second + 3*saveDelay)
	if r, err := a.store.load(); err != nil || r.Place != a.l.place(a.zoom) || r.Place.Page != 2 {
		t.Fatalf("stored %+v: %v", r.Place, err)
	}
	if a.msg != "" || a.saveErr != "" {
		t.Fatalf("saved, still %q", a.msg)
	}
	if a.saveTimer.Stop() {
		t.Fatal("saved, still a wake to come")
	}
}

// A place saved but not synced is saved: nothing tries again.
func TestPlaceUnsynced(t *testing.T) {
	a := markApp(t)
	a.store = Store{file: filepath.Join(unsyncable(t), "a.json")}
	t0 := time.Now()
	a.savePlace(t0, func() {})
	a.l.scroll = a.l.tops[2]
	a.savePlace(t0, func() {})
	a.saveTimer.Stop()
	a.savePlace(t0.Add(saveDelay), func() {})
	if !strings.HasPrefix(a.msg, "Place saved, but ") || a.seen != a.saved || a.saveTimer.Stop() {
		t.Fatalf("%q", a.msg)
	}
}

// After a save that could not be synced the change is there once, its
// message warns, and undo and the marks work on it.
func TestUnsyncedEdits(t *testing.T) {
	a := markApp(t)
	a.store = Store{file: filepath.Join(unsyncable(t), "a.json")}
	check := func(what, msg string, highlights, bookmarks int) {
		t.Helper()
		r, err := a.store.load()
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Highlights) != highlights || len(r.Bookmarks) != bookmarks || fmt.Sprint(r) != fmt.Sprint(a.record) {
			t.Fatalf("%s: stored %+v, shown %+v", what, r, a.record)
		}
		if !strings.HasPrefix(a.msg, msg) || !strings.Contains(a.msg, ", but a power cut may undo this save: ") {
			t.Fatalf("%s: %q", what, a.msg)
		}
	}
	a.selection = []Mark{{Page: 0, Text: "new"}}
	a.press("H")
	check("H", "Highlight saved", 1, 0)
	if a.selection != nil || len(a.undo) != 1 {
		t.Fatalf("still selected %v, %d to undo", a.selection, len(a.undo))
	}
	a.selectedID = a.record.Highlights[0].ID
	a.press("c")
	check("c", "Highlight updated", 1, 0)
	a.press("u")
	check("u", "Highlight restored", 1, 0)
	a.press("u")
	check("u again", "Highlight removed", 0, 0)
	if len(a.undo) != 0 {
		t.Fatalf("%d to undo", len(a.undo))
	}
	a.press("m")
	check("m", "Mark a: page 1", 0, 1)
	a.press("m")
	check("m again", "Mark a removed", 0, 0)
}

// The error from the last tab's save reaches Run, as no tab is left to show
// it; an earlier tab's shows in the next tab.
func TestLastTabSaveError(t *testing.T) {
	s := newTabs(t, config.Default(), "a.pdf", "b.pdf")
	for _, a := range s.tabs {
		a.store.file = filepath.Join(t.TempDir(), "gone", "a.json")
	}
	s.closeTab(0)
	if !strings.HasPrefix(s.tabs[0].msg, "Place not saved: ") {
		t.Fatalf("first tab: %q", s.tabs[0].msg)
	}
	s.closeTab(0)
	if err := s.closeAll(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("last tab: %v", err)
	}
}

// The record taken over is the newest that loads and is for the path, however
// its file is laid out. The others are passed by.
func TestInheritFindsNewest(t *testing.T) {
	const path = `/papers/a "ş" <&> b.pdf`
	record := func(path string, page int) string {
		b, err := json.Marshal(Record{Version: 1, Path: path, Place: Place{Page: page}, Highlights: []Mark{{ID: "a", Text: "words"}}})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	quoted, _ := json.Marshal(path)
	reordered := fmt.Sprintf(`{"Place":{"Page":7},"Highlights":[{"ID":"a","Text":"words"}],"Path":%s,"Version":1}`, quoted)
	for _, c := range []struct {
		name  string
		files []string // the oldest first
		page  int      // 0 is nothing taken over
	}{
		{"none", nil, 0},
		{"other paths", []string{record("/papers/a.pdf", 1), record(path+"x", 2), record("", 3)}, 0},
		{"newest", []string{record(path, 1), record(path, 2), record("/b.pdf", 3)}, 2},
		{"reordered", []string{record(path, 1), reordered}, 7},
		{"indented", []string{record(path, 1), strings.Replace(record(path, 4), `{"Version":1,`, "{\n  \"Version\": 1,\n  ", 1)}, 4},
		{"lowercase", []string{record(path, 1), strings.Replace(record(path, 5), `"Path"`, `"path"`, 1)}, 5},
		{"cut short", []string{record(path, 1), record(path, 2)[:len(record(path, 2))-9]}, 1},
		{"damaged", []string{record(path, 1), "", "null", "[]", `{"Version":1,"Path":3}`, `{"Version":1,"Path":"/pa`}, 1},
		{"newer okur", []string{record(path, 1), strings.Replace(record(path, 2), `"Version":1`, `"Version":2`, 1)}, 1},
		{"long path", []string{record(path, 1), record("/"+strings.Repeat("a", 100<<10), 2)}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			for i, data := range c.files {
				// Named against their age, so that the order read is not it.
				file := filepath.Join(dir, fmt.Sprintf("%d.json", 9-i))
				if err := os.WriteFile(file, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
				at := time.Unix(1e9+int64(i), 0)
				if err := os.Chtimes(file, at, at); err != nil {
					t.Fatal(err)
				}
			}
			s := Store{file: filepath.Join(dir, "new.json"), path: path}
			r, err := s.inherit()
			if err != nil || r.Place.Page != c.page {
				t.Fatalf("page %d, want %d: %v", r.Place.Page, c.page, err)
			}
			if c.page != 0 && (len(r.Highlights) != 1 || !r.Highlights[0].Moved) {
				t.Fatalf("highlights %+v", r.Highlights)
			}
			if _, err := os.Stat(s.file); (err == nil) != (c.page != 0) {
				t.Fatalf("the new record: %v", err)
			}
		})
	}
}

// A record of another path is known by its start: what follows is not read.
func TestOtherPathReadsTheStart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.json")
	if err := os.WriteFile(file, []byte(`{"Version":1,"Path":"/a.pdf","Highlights":[not JSON`), 0600); err != nil {
		t.Fatal(err)
	}
	if !otherPath(file, "/b.pdf") || otherPath(file, "/a.pdf") {
		t.Fatal("the path was not told from the start")
	}
}

// BenchmarkInherit opens a PDF seen for the first time beside the records of
// 1,000 others, 20 highlights each.
func BenchmarkInherit(b *testing.B) {
	dir := b.TempDir()
	r := Record{Version: 1}
	for range 20 {
		r.Highlights = append(r.Highlights, Mark{ID: "a", Text: strings.Repeat("some words ", 12), Quads: make([]pdf.Quad, 3)})
	}
	for i := range 1000 {
		r.Path = fmt.Sprintf("/papers/%d.pdf", i)
		data, err := json.Marshal(r)
		if err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", i)), data, 0600); err != nil {
			b.Fatal(err)
		}
	}
	s := Store{file: filepath.Join(dir, "new.json"), path: "/new.pdf"}
	b.ResetTimer()
	for range b.N {
		if _, err := s.inherit(); err != nil {
			b.Fatal(err)
		}
	}
}
