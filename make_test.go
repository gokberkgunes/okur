package main

import (
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// checkout is a temporary directory with what make needs of okur, copies of
// the protocols in wp, and a home of its own.
type checkout struct {
	t             *testing.T
	dir, wp, home string
}

func newCheckout(t *testing.T) checkout {
	t.Helper()
	for _, tool := range []string{"make", "pkg-config", "wayland-scanner", "install"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	out, err := exec.Command("pkg-config", "--variable=pkgdatadir", "wayland-protocols").Output()
	if err != nil {
		t.Skip("no wayland-protocols: ", err)
	}
	root := t.TempDir()
	c := checkout{t, filepath.Join(root, "okur"), filepath.Join(root, "wp"), filepath.Join(root, "a home")}
	for _, f := range []string{"Makefile", "doc/okur.1", "doc/okur.conf"} {
		c.copy(f, filepath.Join(c.dir, f))
	}
	c.write(filepath.Join(c.dir, "okur"), "the program")
	if err := os.MkdirAll(filepath.Join(c.dir, "internal/display"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		"stable/xdg-shell/xdg-shell.xml",
		"stable/viewporter/viewporter.xml",
		"staging/fractional-scale/fractional-scale-v1.xml",
		"staging/cursor-shape/cursor-shape-v1.xml",
		"unstable/primary-selection/primary-selection-unstable-v1.xml",
		"unstable/xdg-decoration/xdg-decoration-unstable-v1.xml",
	} {
		c.copy(filepath.Join(strings.TrimSpace(string(out)), p), filepath.Join(c.wp, p))
	}
	return c
}

func (c checkout) write(path, text string) {
	c.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

func (c checkout) copy(from, to string) {
	c.t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		c.t.Fatal(err)
	}
	c.write(to, string(b))
}

// make runs make in the checkout, apart from a make that runs this test, and
// returns what it printed.
func (c checkout) make(args ...string) (string, error) {
	c.t.Helper()
	me, err := user.Current()
	if err != nil {
		c.t.Skip(err)
	}
	cmd := exec.Command("make", append([]string{"WP=" + c.wp, "CONFUSER=" + me.Username, "CONFDIR=" + c.home + "/.config/okur"}, args...)...)
	cmd.Dir = c.dir
	for _, e := range os.Environ() {
		k, _, _ := strings.Cut(e, "=")
		if !slices.Contains([]string{"MAKEFLAGS", "MFLAGS", "MAKELEVEL", "MAKEOVERRIDES", "DESTDIR", "PREFIX"}, k) {
			cmd.Env = append(cmd.Env, e)
		}
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (c checkout) must(args ...string) string {
	c.t.Helper()
	out, err := c.make(args...)
	if err != nil {
		c.t.Fatalf("make %s: %v\n%s", args, err, out)
	}
	return out
}

// files lists the files under dir with their modes.
func (c checkout) files(dir string) []string {
	c.t.Helper()
	var list []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		list = append(list, info.Mode().String()+" "+rel)
		return err
	})
	if err != nil {
		c.t.Fatal(err)
	}
	return list
}

// make writes only the bindings that are missing or older than their
// protocol, also in parallel, and leaves none of a protocol it cannot read.
func TestMakeProtocols(t *testing.T) {
	c := newCheckout(t)
	makes := func(what string, want int) {
		t.Helper()
		if out := c.must("-j8", "protocols"); strings.Count(out, "wayland-scanner ") != want {
			t.Errorf("%s: want %d files made:\n%s", what, want, out)
		}
	}
	makes("clean", 12)
	makes("unchanged", 0)
	header := filepath.Join(c.dir, "internal/display/viewporter.h")
	if err := os.Remove(header); err != nil {
		t.Fatal(err)
	}
	makes("one missing", 1)

	xml := filepath.Join(c.wp, "stable/viewporter/viewporter.xml")
	b, err := os.ReadFile(xml)
	if err != nil {
		t.Fatal(err)
	}
	change := func(text string) {
		t.Helper()
		c.write(xml, text)
		later := time.Now().Add(time.Minute) // past the clock's step
		if err := os.Chtimes(xml, later, later); err != nil {
			t.Fatal(err)
		}
	}
	change(strings.Replace(string(b), "<copyright>", "<copyright>\nchanged here", 1))
	c.must("protocols")
	if b, err := os.ReadFile(header); err != nil || !strings.Contains(string(b), "changed here") {
		t.Error("a changed protocol is not in its header: ", err)
	}
	change("<protocol")
	if out, err := c.make("-k", "protocols"); err == nil {
		t.Error("a broken protocol passed:\n", out)
	}
	for _, f := range []string{header, strings.TrimSuffix(header, "h") + "c"} {
		if _, err := os.Stat(f); err == nil {
			t.Error("left of a broken protocol: ", f)
		}
	}

	mine := filepath.Join(c.dir, "internal/display/window.c")
	c.write(mine, "source")
	c.must("clean")
	if got := c.files(filepath.Join(c.dir, "internal")); !slices.Equal(got, []string{"-rw-r--r-- display/window.c"}) {
		t.Error("after clean: ", got)
	}
}

// With DESTDIR make install writes only under it. Without, the config goes to
// the home, beside one that is there.
func TestMakeInstall(t *testing.T) {
	c := newCheckout(t)
	check := func(dir string, want ...string) {
		t.Helper()
		if got := c.files(dir); !slices.Equal(got, want) {
			t.Errorf("%s has %q, want %q", filepath.Base(dir), got, want)
		}
	}
	root := filepath.Dir(c.dir)
	stage, prefix := filepath.Join(root, "a stage"), filepath.Join(root, "a prefix")
	c.must("install", "DESTDIR="+stage, "PREFIX=/usr")
	check(stage, "-rwxr-xr-x usr/bin/okur", "-rw-r--r-- usr/share/doc/okur/okur.conf", "-rw-r--r-- usr/share/man/man1/okur.1")
	if _, err := os.Stat(c.home); err == nil {
		t.Error("a staged install wrote to the home")
	}
	c.must("uninstall", "DESTDIR="+stage, "PREFIX=/usr")
	check(stage)

	c.must("install", "PREFIX="+prefix)
	conf := filepath.Join(c.home, ".config/okur/okur.conf")
	if err := os.WriteFile(conf, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.must("install", "PREFIX="+prefix)
	if b, err := os.ReadFile(conf); string(b) != "mine" {
		t.Error("the user's config was written over: ", err)
	}
	check(c.home, "-rw------- .config/okur/okur.conf", "-rw------- .config/okur/okur.conf.new")
	check(prefix, "-rwxr-xr-x bin/okur", "-rw-r--r-- share/man/man1/okur.1")
}
