# okur

A software-rendered PDF reader for Linux and native Wayland. MuPDF runs in a separate, sandboxed worker. The window uses Wayland shared memory and xkbcommon. The Go module uses the standard library.

## Build and run

Install Go 1.23 or later, a C compiler, pkg-config, and development files for MuPDF, libwayland-client, libxkbcommon, fontconfig, and FreeType. `make` generates the Wayland protocol bindings with wayland-scanner from wayland-protocols, which must be installed too; they are not kept in git, so build with `make`, not `go build` alone. Kernel headers must provide `LANDLOCK_RESTRICT_SELF_TSYNC`. Running the reader requires Landlock ABI 8 or later and seccomp filter synchronization. Okur reports a startup error if it cannot apply both restrictions. Development and testing used Linux amd64, last with Go 1.27.5, GCC 16.2.1, GNU Make 4.4.1, MuPDF 1.28.7, Wayland and wayland-scanner 1.26.0, wayland-protocols 1.50, libxkbcommon 1.13.3, fontconfig 2.18.4 and FreeType 2.15.0.

```sh
make
./okur paper.pdf
make test
make speed PDF=paper.pdf   # how fast pages appear
sudo make install          # okur to /usr/local/bin, its man page, the config to ~/.config/okur
make install DESTDIR=pkg PREFIX=/usr   # for a package: all under pkg
```

With `DESTDIR` no home is touched: the config goes to `share/doc/okur/okur.conf` as a sample, and okur uses the defaults until a user copies it. `make` generates a binding again only when it is missing or older than its protocol. Files of another wayland-protocols version may carry old dates: run `make clean` after installing one.

## Reading

`man okur` has it all. Settings and keys live in `~/.config/okur/okur.conf`. `make install` writes it from [doc/okur.conf](doc/okur.conf), which lists every setting and key with its default. Edits count at the next key press. Okur can run independently of your Zathura and Sioyek installations.

| Action | Default bindings |
| --- | --- |
| Scroll | `h/j/k/l` pan left/down/up/right. Left/Right also pan. `d` moves a screen down with 10% overlap. Shift+Space/Space move half a screen. Page Up/Down and Ctrl+u/d move a screen. |
| Turn pages | `J`, `D`, or Down for next page. `K`, `U`, or Up for previous page. |
| Jump | `gg` or Home for the start, `G` or End for the last page. A number followed by `gg`, `G`, or Enter jumps to that page. |
| Jump history | Backspace, Ctrl+o, or Ctrl+Left goes back. Shift+Backspace, Ctrl+i, or Ctrl+Right goes forward. |
| Zoom and rotate | `=` or `+` zooms in, `-` zooms out. `s` fits width, `a` fits the current page, both also after the window changes size, and `R` rotates clockwise. A number followed by Backspace or Ctrl+z sets a zoom percentage. Ctrl+wheel zooms around the pointer. |
| Outline | `t` shows the outline in a box in the middle of the window, as Zathura's index, with the section in view selected. `j/k` move, `d/u` a screen, `gg`/`G` to the ends; Enter or a click jumps there; `t`, Escape or a click outside closes it. |
| Marks | Marks are lines, shown underlined with their letter in the margin. `m` marks the line under the pointer, or the first line in view, with the first free letter: `a`, `b`, `c`, and so on. `m` on a marked line removes its mark; `u` takes back either. `''` goes back to where the last jump came from, as in lf. `]` and `[` go to the next and previous mark, as Neovim's `:cnext` and `:cprev`. |
| Highlights | `gh` lists the highlights in the same box, in paper order, as Sioyek's: color, page, text and note. The page follows the cursor and selects the highlight under it; Enter keeps it selected for `e`, `c` and `dh`; `d` or Delete deletes it; Escape goes back. Highlights not found in a new version are listed last, as `p.?`. |
| Mark list | `'`, `` ` `` or `b` lists every mark in a box in the middle of the window, as Neovim's quickfix list; the page follows the cursor. `j`/`k` or the arrows move, Enter jumps, `d` or Delete removes, Escape or `q` goes back, `b` keeps the place. |
| Find text | `/` searches forward and `?` searches backward. The query, a note or a password is edited as in a shell: Ctrl+w, Ctrl+u, Ctrl+k, Ctrl+a/e, the arrows; Ctrl+v pastes. Enter submits. `n/N` move forward/backward through matches. A query with a capital letter matches case. All matches are highlighted and counted. Escape closes only the top thing: a preview, a list or a selection first, the search last. |
| Select and copy | Drag across text or double-click a word. Right-drag, or drag with Ctrl or Shift, selects a box and the text in it, as old Zathura did. What you select is also the primary selection, for a middle click elsewhere. Ctrl+c copies. |
| Highlight | `H`, middle-click, or right-click saves the selection, and the new highlight stays selected. A highlight with a note has a small square at its start; point at it to read the note. Click a saved highlight to select it, then `e` edits its note, `c` cycles its color, and `dh` or Delete removes it. `u` or Ctrl+z undoes the last change to a highlight or a mark: a new, deleted, recolored or noted highlight, a new or removed mark. Enter saves a note. |
| Follow a link | Click an internal link to jump. Right-click it to preview the destination: the wheel over the preview scrolls it, Enter goes there, Escape dismisses it. A paper without links still names what it refers to: click "Figure 3", "Eq. (4)", "[14]" or "Smith et al. (2020)" to go there, right-click to preview it, as Sioyek's smart jump. Point at a web link to see its address on the status line; click to open it in your browser. Only `http` and `https` links open. |
| Tabs | A PDF opened while okur runs joins its window as a tab; `tabs = false` in the config turns this off. The second `okur` ends once the window has taken the PDF; if it then fails to open, the window's status line names it. Once there are two, their names show at the right end of the status line, as in dwl's bar; `tabbar = top` or `bottom` gives them a line of their own, and `statusbar_position = top` moves the status line up. Ctrl+1 to Ctrl+5 or a click show a tab; Tab lists the tabs in the middle box, as the marks list: typing finds a tab as fzf does, marking the letters found; with nothing typed `1` to `9` show a tab at once; `J`/`K`, the arrows or Ctrl+n/p move, Enter shows, Delete closes one, all set in the config's `[keys:tabs]`; a middle click or `q` closes it; Ctrl+Shift+d, or dragging a name down out of the bar, moves it to a window of its own. `okur --new paper.pdf` opens a window of its own. |
| Window | F11 toggles fullscreen. Ctrl+r turns pages dark or light. `B`, Ctrl+b, or Ctrl+n toggles the status bar. `q` closes the tab shown, or the reader with one tab. `Q` closes them all. |

The normal reading layout follows your Zathura choices where the viewers disagree on Space and the arrows. Plain Backspace follows Sioyek’s jump history, while a numeric prefix selects Zathura’s percentage zoom. Ctrl+r is Zathura’s recolor: dark pages keep the hue of colored figures. Every color is set in the config: highlights, selection, search matches, the status line, and dark pages.

Reading positions and highlights are stored under `$XDG_STATE_HOME/okur` (default `~/.local/state/okur`). Records are keyed by the SHA-256 of the document so a rename preserves annotations. A new version saved over the old one, under the same name, takes over its place and highlights: okur finds each highlight again by its text, on the page nearest where it was. Highlights whose text is gone are kept but hidden; `man okur` has the details. Highlights are saved immediately. Reading position is also saved on normal close. The source PDF is opened read-only.

A PDF with a password asks for it in a black box in the window. The status line, lists and notes use a system font, found by fontconfig and drawn with FreeType: `font = monospace:size=11` in the config, as foot and fuzzel name theirs.
