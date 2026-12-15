# TwinPane assets

Two side-by-side panels, the left one active. Only the README uses these
files; the program doesn't need them.

| File | Use |
|---|---|
| `twinpane-icon.svg` | app icon: panels on a navy rounded square (vector source) |
| `twinpane-icon-1024.png`, `-512.png`, `-256.png` | icon exports |
| `twinpane-mark.svg`, `twinpane-mark-512.png` | panels only, transparent background, for light and dark backgrounds |
| `twinpane-wordmark-light.svg` / `.png` | mark + "TwinPane" for **light** backgrounds (dark text), transparent |
| `twinpane-wordmark-dark.svg` / `.png` | mark + "TwinPane" for **dark** backgrounds (light text), transparent |
| `twinpane-logo-animated.svg` | the logo the README shows: mark + wordmark, animated, self-contained |
| `demo.gif` | the demo in the README introduction, recorded from the real binary |

The two wordmarks are the static logo the README showed before the animated
one; they stay here as the version to revert to.

Colours: navy `#0B1D30`, cyan `#22D3EE`, blue `#3B82F6`. In the wordmark,
"Pane" is `#0284C7` on light backgrounds and `#22D3EE` on dark ones.

The wordmark is set in Inter Bold (SIL Open Font License), converted to
outlines, so the SVGs don't need the font. `make_assets.py` regenerates every
file except the animated README logo; it is only needed when the design
changes (see the script header for its requirements).

`twinpane-logo-animated.svg` is hand-authored: a file is lifted out of the
left pane, carried across the gap into the twin pane's dashed slot while the
status line fills and focus hands over with it, then it travels back. The
loop is 12 s with no visible seam, the first frame is a complete logo on its
own (that is what `prefers-reduced-motion` holds), and `prefers-color-scheme`
switches the ink between dark and light, so one file serves both README
themes. Because it is loaded as an image, it must stay self-contained — no
scripts, no external font, image or stylesheet — and animate only `transform`
and `opacity`. Open it in a browser to watch it.

`demo.gif` is not drawn by hand: `scripts/demo/record_demo.py` runs the built
binary in a pseudo-terminal against a throwaway home folder, captures the
screen and writes the GIF (`--keep` also saves the frames). Re-record it after
a visible change with:

    pip install pyte pillow
    go build -o /tmp/twinpane ./cmd/twinpane
    python3 scripts/demo/record_demo.py --bin /tmp/twinpane --out assets/demo.gif

The logo is part of TwinPane and covered by the project's
[MIT License](../LICENSE).
