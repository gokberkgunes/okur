PREFIX = /usr/local
GO = go
# The config goes to whoever ran make, also under sudo.
CONFUSER = $(or $(SUDO_USER),$(USER))
CONFDIR = $(shell getent passwd $(CONFUSER) | cut -d: -f6)/.config/okur

# The Wayland protocols okur speaks. wayland-scanner writes their C code into
# internal/display, as dwl does; it is not kept in git.
WP = $(shell pkg-config --variable=pkgdatadir wayland-protocols)
PROTOCOLS = stable/xdg-shell/xdg-shell stable/viewporter/viewporter \
	staging/fractional-scale/fractional-scale-v1 staging/cursor-shape/cursor-shape-v1 \
	unstable/primary-selection/primary-selection-unstable-v1 \
	unstable/xdg-decoration/xdg-decoration-unstable-v1
BINDINGS = $(foreach p,$(notdir $(PROTOCOLS)),internal/display/$(p).h internal/display/$(p).c)

all: build

protocols: $(BINDINGS)

vpath %.xml $(addprefix $(WP)/,$(dir $(PROTOCOLS)))
internal/display/%.h: %.xml
	wayland-scanner client-header $< $@
internal/display/%.c: %.xml
	wayland-scanner private-code $< $@

# A scanner that fails half-way leaves no file that looks made.
.DELETE_ON_ERROR:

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

# install only copies. Build first with make. With DESTDIR, for a package,
# everything goes under it, the config as a sample, and no home is touched.
install:
	@test -f okur || { echo "run make first" >&2; exit 1; }
	install -Dm755 okur "$(DESTDIR)$(PREFIX)/bin/okur"
	install -Dm644 doc/okur.1 "$(DESTDIR)$(PREFIX)/share/man/man1/okur.1"
ifneq ($(DESTDIR),)
	install -Dm644 doc/okur.conf "$(DESTDIR)$(PREFIX)/share/doc/okur/okur.conf"
else
	install -d -m 700 -o $(CONFUSER) -g $$(id -gn $(CONFUSER)) "$(CONFDIR)"
	f="$(CONFDIR)/okur.conf"; test -e "$$f" && f="$$f.new"; \
	install -m 600 -o $(CONFUSER) -g $$(id -gn $(CONFUSER)) doc/okur.conf "$$f"
endif

uninstall:
	rm -f "$(DESTDIR)$(PREFIX)/bin/okur"
	rm -f "$(DESTDIR)$(PREFIX)/share/man/man1/okur.1"
ifneq ($(DESTDIR),)
	rm -f "$(DESTDIR)$(PREFIX)/share/doc/okur/okur.conf"
endif

clean:
	rm -f okur $(BINDINGS)

.PHONY: all build protocols test speed install uninstall clean
