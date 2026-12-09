PREFIX = /usr/local
BINDIR = $(PREFIX)/bin
MANDIR = $(PREFIX)/share/man/man1
GO = go
# The config goes to whoever ran make, also under sudo.
CONFUSER = $(or $(SUDO_USER),$(USER))
CONFDIR = $(shell getent passwd $(CONFUSER) | cut -d: -f6)/.config/okur

all: build

# The C bindings of the Wayland protocols okur speaks: wayland-scanner makes
# them from wayland-protocols, as dwl makes its own. They are not kept in git.
WAYLAND_PROTOCOLS = $(shell pkg-config --variable=pkgdatadir wayland-protocols)
WAYLAND_SCANNER = $(shell pkg-config --variable=wayland_scanner wayland-scanner)
PROTOCOLS = stable/xdg-shell/xdg-shell stable/viewporter/viewporter \
	staging/fractional-scale/fractional-scale-v1 staging/cursor-shape/cursor-shape-v1 \
	unstable/primary-selection/primary-selection-unstable-v1 \
	unstable/xdg-decoration/xdg-decoration-unstable-v1
vpath %.xml $(addprefix $(WAYLAND_PROTOCOLS)/,$(dir $(PROTOCOLS)))
BINDINGS = $(foreach p,$(notdir $(PROTOCOLS)),internal/display/$(p).h internal/display/$(p).c)

internal/display/%.h: %.xml
	$(WAYLAND_SCANNER) client-header $< $@
internal/display/%.c: %.xml
	$(WAYLAND_SCANNER) private-code $< $@

# okur needs cgo: MuPDF, wayland-client, xkbcommon, fontconfig and freetype2.
build: $(BINDINGS)
	CGO_ENABLED=1 $(GO) build -trimpath -ldflags '-s -w' -o okur .

test: $(BINDINGS)
	CGO_ENABLED=1 $(GO) vet ./...
	CGO_ENABLED=1 $(GO) test ./...

# How fast pages appear and search finds: make speed, or
# make speed PDF="a.pdf b.pdf" WORKERS=2.
speed: $(BINDINGS)
	CGO_ENABLED=1 OKUR_SPEED=1 OKUR_SPEED_PDF="$(abspath $(PDF))" OKUR_SPEED_WORKERS="$(WORKERS)" $(GO) test -count=1 -v -run 'TestSpeed$$' ./internal/reader/

# install only copies. Build first with make.
install:
	@test -f okur || { echo "run make first" >&2; exit 1; }
	mkdir -p $(DESTDIR)$(BINDIR) $(DESTDIR)$(MANDIR)
	cp -f okur $(DESTDIR)$(BINDIR)/okur
	chmod 755 $(DESTDIR)$(BINDIR)/okur
	cp -f doc/okur.1 $(DESTDIR)$(MANDIR)/okur.1
	chmod 644 $(DESTDIR)$(MANDIR)/okur.1
	install -d -m 700 -o $(CONFUSER) -g $$(id -gn $(CONFUSER)) $(CONFDIR)
	f=$(CONFDIR)/okur.conf; test -e $$f && f=$$f.new; \
	install -m 600 -o $(CONFUSER) -g $$(id -gn $(CONFUSER)) doc/okur.conf $$f

uninstall:
	rm -f $(DESTDIR)$(BINDIR)/okur $(DESTDIR)$(MANDIR)/okur.1

clean:
	rm -f okur $(BINDINGS)

.PHONY: all build test speed install uninstall clean
