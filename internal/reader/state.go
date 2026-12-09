package reader

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"okur/internal/pdf"
	"os"
	"path/filepath"
	"syscall"
)

type Place struct {
	Page     int
	X, Y     float64
	Zoom     float64
	Rotation int
}
type Mark struct {
	ID    string
	Note  string `json:",omitempty"`
	Color int    `json:",omitempty"`
	Page  int
	Text  string
	Quads []pdf.Quad
}
type Record struct {
	Version    int
	Path       string
	Place      Place
	Highlights []Mark
}
type Store struct{ file, path string }

func OpenStore(doc *os.File, path string) (Store, Record, error) {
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
	stat, e := doc.Stat()
	if e != nil {
		return Store{}, Record{}, e
	}
	sum := sha256.New()
	if _, e = io.Copy(sum, io.NewSectionReader(doc, 0, stat.Size())); e != nil {
		return Store{}, Record{}, e
	}
	path, e = filepath.Abs(path)
	if e != nil {
		return Store{}, Record{}, e
	}
	s := Store{filepath.Join(dir, hex.EncodeToString(sum.Sum(nil))+".json"), path}
	r, e := s.load()
	return s, r, e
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

// Merge new marks under the lock so another window's annotations survive.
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
	return r, e
}
