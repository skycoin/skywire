package cxagents

import "embed"

// CxTetrisMatchFolders holds the CX sources of the two player Tetris: the
// match and the files of t0-tetris-cx it runs with. The saved state and the
// registry of t0-tetris-cx are left out, as they use sys/cipher, which keeps
// the cx runtime of a process to one program.
//
//go:embed t0-tetrismatch-cx/*.cx
//go:embed t0-tetrismatch-cx/t1-match-link/*.cx
//go:embed t0-tetris-cx/N00101-tetris-argument-value-read.cx
//go:embed t0-tetris-cx/N00207-tetris-autoplay-plan.cx
//go:embed t0-tetris-cx/t2-tetris-pieces/*.cx
//go:embed t0-tetris-cx/t3-tetris-board/N001*.cx
//go:embed t0-tetris-cx/t3-tetris-board/N00201-board-piece-fit.cx
//go:embed t0-tetris-cx/t3-tetris-board/N00202-board-piece-spawn-lock-fall.cx
//go:embed t0-tetris-cx/t3-tetris-board/N00203-board-state-initialize-turn-cell.cx
//go:embed t0-tetris-cx/t4-tetris-input/*.cx
//go:embed t0-tetris-cx/t4-tetris-render/*.cx
var CxTetrisMatchFolders embed.FS
