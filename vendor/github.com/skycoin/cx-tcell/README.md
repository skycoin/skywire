# cx-tcell

The library `tcell` for [CX](https://github.com/skycoin/skycoin-cx). It binds
[github.com/gdamore/tcell/v3](https://github.com/gdamore/tcell), so a CX
program draws a text interface on the terminal and reads its keys. A CX
program imports it as `sys/tcell`.

It is a Go module of its own. `Library()` describes its functions to the
registration API of skycoin-cx, t4-cx-runtime-extension, mostly through its
adapters (see docs/Wrappinggolanglibraries.md of skycoin-cx). How a CX
program gets a Go library it imports is still being decided there. Until
then [cmd/cx](cmd/cx/main.go) builds a cx with the library linked:

```sh
go install github.com/skycoin/cx-tcell/cmd/cx@latest
cx --enable=tcell program.cx
```

A program uses the library only under `--enable=tcell`, since it reaches the
terminal. The old loop and vm run it. `cx build` and native executables refuse
the functions. cx closes a screen a program left open when the run ends.

Each program has its own screen, so a Go host that runs CX programs with
`cx.ProgramRun` runs several that draw at the same time. `tcell.ScreenOpen`
takes the screen of `ProgramRunOptionsScreen` when the host gives one, and the
terminal of the process otherwise, which one program at a time can open.

## Functions

| Function | Does |
|---|---|
| `tcell.ScreenOpen() (opened bool, problem str)` | Opens the screen the host gave the program, or the terminal of the process. Under js/wasm it is the terminal bottle's proc gave the program, as the skywire desk shell (websh) does. False with the problem when it fails. |
| `tcell.ScreenOpenSimulated(columns i32, rows i32) (opened bool, problem str)` | Opens a simulated screen with 2^24 colors. Nothing reaches the terminal and EventRead never waits. For tests. |
| `tcell.ScreenClose()` | Gives the terminal back. Does nothing when no screen is open. |
| `tcell.ScreenSizeGet() (columns i32, rows i32)` | The size of the screen, 0 and 0 when none is open. |
| `tcell.ScreenClear()` | Blanks every cell. |
| `tcell.ScreenShow()` | Writes the cells that changed to the terminal. |
| `tcell.ScreenRedraw()` | Writes every cell again, as after a resize. |
| `tcell.CursorHide()` | Hides the cursor. |
| `tcell.CellSet(x i32, y i32, text str, foreground i32, background i32, attributes i32)` | Puts the first character of text at column x and row y, counted from 0. |
| `tcell.CellGet(x i32, y i32) (text str, foreground i32, background i32, attributes i32)` | The character and style of a cell as the next ScreenShow shows it, "" for a blank cell. |
| `tcell.TextSet(x i32, y i32, text str, foreground i32, background i32, attributes i32)` | Puts text from column x on row y, two cells for a wide character, up to the right edge. |
| `tcell.EventRead(timeoutMilliseconds i32) (kind i32, key i32, character i32, modifiers i32, columns i32, rows i32)` | Waits up to the timeout for a key or a resize, forever when it is negative. |
| `tcell.EventKeyPost(key i32, character i32, modifiers i32)` | Queues a key as if the terminal sent it. Posted keys come before the keys of the terminal. |

## Numbers

CX has no hex literals, so the tables give decimal values.

### Colors

| Value | Color |
|---|---|
| -1 | the default color of the terminal |
| 0 to 16777215 | the RGB color 0xRRGGBB, 16711680 is red |
| 16777216 + n | color n of the 256 of the terminal palette |

| Palette color | n | Value |
|---|---|---|
| Gray | 8 | 16777224 |
| Red | 9 | 16777225 |
| Lime | 10 | 16777226 |
| Yellow | 11 | 16777227 |
| Blue | 12 | 16777228 |
| Fuchsia | 13 | 16777229 |
| Aqua | 14 | 16777230 |
| White | 15 | 16777231 |

### Attributes

Add them together.

| Attribute | Value |
|---|---|
| bold | 1 |
| dim | 2 |
| italic | 4 |
| underline | 8 |
| blink | 16 |
| reverse | 32 |
| strikethrough | 64 |

### Event kinds

| Kind | Value | Fields |
|---|---|---|
| none | 0 | the timeout passed, or a simulated screen has no posted key |
| key | 1 | key, character, modifiers, and the size of the screen |
| resize | 2 | the new columns and rows |
| closed | 3 | no screen is open, or the terminal went away |

### Keys

The key is the `tcell.Key` value. A printable key is `KeyRune` with its
character, the Unicode code point.

| Key | Value | Key | Value |
|---|---|---|---|
| Backspace | 8 | Home | 268 |
| Tab | 9 | End | 269 |
| Enter | 13 | Insert | 270 |
| Esc | 27 | Delete | 271 |
| Ctrl-A to Ctrl-Z | 65 to 90, with the Ctrl modifier | PgUp | 266 |
| Rune | 256 | PgDn | 267 |
| Up | 257 | Backtab | 278 |
| Down | 258 | F1 to F12 | 279 to 290 |
| Right | 259 | | |
| Left | 260 | | |

### Modifiers

| Modifier | Value |
|---|---|
| Shift | 1 |
| Ctrl | 2 |
| Alt | 4 |
| Meta | 8 |
| Hyper | 16 |

## Example

```go
package main

import "sys/tcell"

func main() {
	var opened bool
	var problem str
	opened, problem = tcell.ScreenOpen()
	if !opened {
		printf("%s\n", problem)
		return
	}
	tcell.CursorHide()
	tcell.TextSet(2, 1, "press a key, or wait 3 s", 16777230, -1, 1)
	tcell.ScreenShow()
	var kind i32
	var key i32
	var character i32
	var modifiers i32
	var columns i32
	var rows i32
	// The first event of a terminal is a resize to its size.
	kind = 2
	for kind == 2 {
		kind, key, character, modifiers, columns, rows = tcell.EventRead(3000)
	}
	tcell.ScreenClose()
	printf("kind %d key %d character %d\n", kind, key, character)
}
```

## Tests

```sh
go vet ./...
golangci-lint run ./...
go test ./...
```

The tests draw on a simulated screen and on a mock terminal, so they need no
terminal. `testdata/screen.cx` runs through cx with the library registered.
