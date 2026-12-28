PREFIX = /usr/local
GO = go
# The config goes to whoever ran make, also under sudo.
CONFUSER = $(or $(SUDO_USER),$(USER))
CONFDIR = $(shell getent passwd $(CONFUSER) | cut -d: -f6)/.config/okur

# The Wayland protocols okur speaks. wayland-scanner writes their C code into
# internal/display, as dwl does; it is not kept in git.
WP = $(shell pkg-config --variable=pkgdatadir wayland-protocols)
PROTOCOLS = $(WP)/stable/xdg-shell/xdg-shell.xml \
	$(WP)/stable/viewporter/viewporter.xml \
	$(WP)/staging/fractional-scale/fractional-scale-v1.xml \
	$(WP)/staging/cursor-shape/cursor-shape-v1.xml \
	$(WP)/unstable/primary-selection/primary-selection-unstable-v1.xml \
	$(WP)/unstable/xdg-decoration/xdg-decoration-unstable-v1.xml

all: build

protocols:
	for x in $(PROTOCOLS); do n=internal/display/$$(basename $$x .xml); \
		wayland-scanner client-header $$x $$n.h && wayland-scanner private-code $$x $$n.c || exit; done

# okur needs cgo: MuPDF, wayland-client, xkbcommon, fontconfig and freetype2.
build: protocols
	CGO_ENABLED=1 $(GO) build -trimpath -ldflags '-s -w' -o okur .

test: protocols
	CGO_ENABLED=1 $(GO) vet ./...
	CGO_ENABLED=1 $(GO) test ./...

# How fast pages appear and search finds: make speed, or
# make speed PDF="a.pdf b.pdf" WORKERS=2, or on other generated papers:
# make speed PAPER="scan alpha vector long".
speed: protocols
	CGO_ENABLED=1 OKUR_SPEED=1 OKUR_SPEED_PDF="$(abspath $(PDF))" OKUR_SPEED_PAPER="$(PAPER)" OKUR_SPEED_WORKERS="$(WORKERS)" $(GO) test -count=1 -v -run 'TestSpeed$$' ./internal/reader/

# install only copies. Build first with make.
install:
	@test -f okur || { echo "run make first" >&2; exit 1; }
	install -Dm755 okur $(PREFIX)/bin/okur
	install -Dm644 doc/okur.1 $(PREFIX)/share/man/man1/okur.1
	install -d -m 700 -o $(CONFUSER) -g $$(id -gn $(CONFUSER)) $(CONFDIR)
	f=$(CONFDIR)/okur.conf; test -e $$f && f=$$f.new; \
	install -m 600 -o $(CONFUSER) -g $$(id -gn $(CONFUSER)) doc/okur.conf $$f

uninstall:
	rm -f $(PREFIX)/bin/okur $(PREFIX)/share/man/man1/okur.1

clean:
	rm -f okur internal/display/*-v1.[ch] internal/display/xdg-shell.[ch] internal/display/viewporter.[ch]

.PHONY: all build protocols test speed install uninstall clean
