package reader

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"okur/internal/pdf"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type Place struct {
	Page     int
	X, Y     float64
	Zoom     float64
	Rotation int
}

// Mark is a highlight on one page; a highlight across pages is a Mark per
// page with one ID. Moved marks came from an earlier version of the PDF and
// are not found in this one yet: their Page and Quads are the old version's.
type Mark struct {
	ID    string
	Note  string `json:",omitempty"`
	Color int    `json:",omitempty"`
	Page  int
	Text  string
	Quads []pdf.Quad
	Moved bool `json:",omitempty"`
}

// Bookmark is a marked line, its Key the letter m gave it. Line is the
// line's box in page coordinates, (X, Y) its corner, and Text its text. A mark made where no
// text was has only its place, the top of the view, at (X, Y). Moved marks
// came from an earlier version of the PDF and are not found in this one yet.
type Bookmark struct {
	Key   string `json:",omitempty"`
	Page  int
	X, Y  float64
	Line  pdf.Quad
	Text  string `json:",omitempty"`
	Moved bool   `json:",omitempty"`
}

// marksLine reports whether b marks a line, not only a place.
func (b Bookmark) marksLine() bool { return b.Line != pdf.Quad{} }

type Record struct {
	Version    int
	Path       string
	Place      Place
	Highlights []Mark
	Bookmarks  []Bookmark `json:",omitempty"`
}
type Store struct{ file, path string }

// hashFile is the SHA-256 of f's first size bytes, in hex. A file cut short
// meanwhile is errChanged.
func hashFile(ctx context.Context, f *os.File, size int64) (string, error) {
	sum := sha256.New()
	n, err := io.Copy(sum, untilDone{ctx, io.NewSectionReader(f, 0, size)})
	if err != nil {
		return "", err
	}
	if n != size {
		return "", errChanged
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// untilDone reads from r until ctx ends.
type untilDone struct {
	ctx context.Context
	r   io.Reader
}

func (u untilDone) Read(p []byte) (int, error) {
	if err := u.ctx.Err(); err != nil {
		return 0, err
	}
	return u.r.Read(p)
}

// OpenStore finds the record of the document at path whose hash is sum, or
// starts one.
func OpenStore(sum, path string) (Store, Record, error) {
	home := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(home) {
		h, e := os.UserHomeDir()
		if e != nil {
			return Store{}, Record{}, e
		}
		home = filepath.Join(h, ".local", "state")
	}
	dir := filepath.Join(home, "okur")
	if e := os.MkdirAll(dir, 0700); e != nil {
		return Store{}, Record{}, e
	}
	path, e := filepath.Abs(path)
	if e != nil {
		return Store{}, Record{}, e
	}
	s := Store{filepath.Join(dir, sum+".json"), path}
	if _, e := os.Stat(s.file); errors.Is(e, os.ErrNotExist) {
		r, e := s.inherit()
		return s, r, e
	}
	r, e := s.load()
	return s, r, e
}

// inherit starts the record of a PDF seen for the first time from the
// record last saved for the same path: a new version of a paper saved where
// the old one was. The place carries over, and highlights with text are
// Moved until the reader finds them in this version. The old record stays,
// for the old version. The new one is written at once, so closing okur
// before the highlights are found keeps them.
func (s Store) inherit() (Record, error) {
	dir := filepath.Dir(s.file)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return Record{Version: 1}, err
	}
	var old Record
	var newest time.Time
	for _, e := range entries {
		file := filepath.Join(dir, e.Name())
		if !e.Type().IsRegular() || !strings.HasSuffix(file, ".json") || file == s.file {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().After(newest) {
			continue
		}
		if otherPath(file, s.path) {
			continue
		}
		if r, err := (Store{file: file}).load(); err == nil && r.Path == s.path {
			old, newest = r, info.ModTime()
		}
	}
	if newest.IsZero() {
		return Record{Version: 1}, nil
	}
	for i := range old.Highlights {
		old.Highlights[i].Moved = old.Highlights[i].Text != ""
	}
	for i := range old.Bookmarks {
		old.Bookmarks[i].Moved = old.Bookmarks[i].Text != ""
	}
	r, err := s.Save(old.Place, func(r *Record) {
		if len(r.Highlights) == 0 {
			r.Highlights = old.Highlights
		}
		if len(r.Bookmarks) == 0 {
			r.Bookmarks = old.Bookmarks
		}
	})
	if published(err) {
		err = nil // if it is lost, the old record is there to inherit again
	}
	return r, err
}

// otherPath reports whether the record in file is surely for another path
// than path. It reads no further than the path, which Save writes before the
// highlights: decoding all of every record made a new PDF slow to open. A
// file laid out otherwise is for load to judge.
func otherPath(file, path string) bool {
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 64<<10))
	for _, want := range []json.Token{json.Delim('{'), "Version", 1.0, "Path"} {
		if got, err := d.Token(); err != nil || got != want {
			return false
		}
	}
	got, err := d.Token()
	saved, ok := got.(string)
	return err == nil && ok && saved != path
}

func (s Store) load() (Record, error) {
	r := Record{Version: 1}
	f, e := os.Open(s.file)
	if errors.Is(e, os.ErrNotExist) {
		return r, nil
	}
	if e != nil {
		return r, e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return r, e
	}
	if info.Size() > 32<<20 {
		return r, errors.New("reading state exceeds size limit")
	}
	if e = json.NewDecoder(f).Decode(&r); e != nil {
		return r, e
	}
	if r.Version != 1 {
		return r, fmt.Errorf("unsupported reading state version %d", r.Version)
	}
	return r, nil
}

// unsyncedError is Save's error when the record is in place, for every
// window to read, but its directory could not be synced: a power cut may
// bring the old record back.
type unsyncedError struct{ err error }

func (e unsyncedError) Error() string { return "a power cut may undo this save: " + e.err.Error() }
func (e unsyncedError) Unwrap() error { return e.err }

// published reports whether Save, which returned err, put the record in
// place. Then its edit must not be made again.
func published(err error) bool {
	var u unsyncedError
	return err == nil || errors.As(err, &u)
}

// syncDir makes a rename in dir last through a power cut. EINVAL is a file
// system that syncs no directories: nothing more can be done there.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	if err = d.Sync(); errors.Is(err, syscall.EINVAL) {
		return nil
	}
	return err
}

// Save merges new marks under the lock so another window's annotations
// survive. After an unsyncedError the record returned is the one saved;
// after any other error the old one is still in place.
func (s Store) Save(p Place, edit func(*Record)) (Record, error) {
	lock, e := os.OpenFile(s.file+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return Record{}, e
	}
	defer lock.Close()
	if e = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); e != nil {
		return Record{}, e
	}
	r, e := s.load()
	if e != nil {
		return r, e
	}
	r.Path = s.path
	r.Place = p
	if edit != nil {
		edit(&r)
	}
	data, e := json.Marshal(r)
	if e != nil {
		return r, e
	}
	if len(data) > 32<<20 {
		return r, errors.New("reading state exceeds size limit")
	}
	f, e := os.CreateTemp(filepath.Dir(s.file), ".record-*")
	if e != nil {
		return r, e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(data); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e == nil {
		e = os.Rename(f.Name(), s.file)
	}
	if e != nil {
		return r, e
	}
	if e = syncDir(filepath.Dir(s.file)); e != nil {
		return r, unsyncedError{e}
	}
	return r, nil
}
