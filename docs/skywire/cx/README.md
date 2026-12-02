# skywire cx

[← skywire](../README.md)

```
┌─┐─┐ ┬
│  ┌┴┬┘
└─┘┴ └─
v0.9.0-alpha2.0.20261202225547-5db326366f2b built with go1.27.4
```

## Usage

```
skywire cx [flags] [source-files] [++program-arguments]
```

## Subcommands

- [build](build/README.md) — Build an executable of a CX program
- [chain](chain/README.md) — Run a CX program as the state of a chain
- [cores](cores/README.md) — Build the cx build cores into the user cache, for a cx from go install
- [env](env/README.md) — Print the CX environment (GOROOT, GOPATH, CX version, binary location)
- [record](record/README.md) — Check and print a host command record
- [shell](shell/README.md) — Run a shell script with the in-process builtins of cxshell
- [version](version/README.md) — Print the CX version

## Examples

```
cx hello.cx                        run a program
  cx --heap-max 128M prog.cx ++n=3   run with a larger heap and an argument
  cx -ast prog.cx                    every flag also takes one dash
  cx                                 start the REPL
  cx build -o hello hello.cx         build an executable
```

## Flags

```
      --ast                   Print the AST of the source files instead of running them
      --cxpath string         Workspace directory, used instead of the CXPATH environment variable
      --debug-file-access     Print each file the compiler opens, creates or stats. Also -Df.
      --debug-go-stack        Print the Go stack of a CX runtime error, to debug cx itself
      --debug-profile int     Print the time of each compile and run phase, and write CPU and heap profiles of parsing to <cx binary>_parse_cpu.pprof and _parse_mem.pprof at this many CPU samples per second. View them with go tool pprof. Also -Dp.
      --disable string        System libraries and library operations the program may not call, in the form of --enable, applied after it, such as terminal or terminal.InputLineRead. See System libraries in LanguageGuide.md.
      --enable string         System libraries and library operations the program may call, a comma separated list of the libraries file, net, osproc, cipher and terminal and of single operations such as cipher.HashStateNew. terminal is enabled by default. A program that uses a cipher, file, net or terminal operation that is not enabled is refused before it runs, and a call into osproc that is not enabled is the runtime error CX_RUNTIME_LIBRARY_DISABLED. See System libraries in LanguageGuide.md.
      --env                   Print the CX environment (GOROOT, GOPATH, CX version, binary location) and exit
      --executor string       Loop that runs the program: auto runs it on the flat vm when every function lowers and on the old loop otherwise, old and vm force one loop. vm fails on a program that does not lower. (default "auto")
      --file-system string    Backing of the file opcodes: os, the host directory --sandbox names, or memory, a ram disk that starts empty. Defaults to os, and to memory under js/wasm. A program gives the same results on both.
      --heap-initial string   Initial heap size of the CX virtual machine in bytes. The suffixes G, M and K (or g, m and k) mean gigabytes, megabytes and kilobytes. Also -hi.
      --heap-max string       Heap cap of the CX virtual machine, 64M by default, in the units of -heap-initial. The heap is allocated once at this size when the program loads, a program that needs more stops with an out of memory error, and cx build stores the cap in the built program. A -heap-max below -heap-initial lowers the initial heap to it. Also -hm.
  -h, --help                  Print this help
  -l, --lexer                 Print the lexer tokens of the first source file instead of running it
      --lexer-output string   File that -lexer writes the tokens to instead of stdout
      --max-heap-free float   Fraction of the heap, from 0.0 to 1.0, that may be free after a garbage collection. The heap shrinks when more is free. 0 keeps the default of 0.7.
      --min-heap-free float   Fraction of the heap, from 0.0 to 1.0, kept free after a garbage collection. The heap grows when less is free. 0 keeps the default of 0.4.
      --net-record string     Write every batch of the net library to this replay record, see docs/Networking.md
      --net-replay string     Run the net library from this replay record and open no socket, see docs/Networking.md
      --output-mode string    How the prints of a vm run, an image or a native executable reach the terminal: batch writes when the output buffer fills, at os.OutputFlush and at exit, instant writes every print, thread hands every print to a second thread that writes it. cx build stores it in the program. The old loop writes every print. See Output modes in LanguageGuide.md. (default "batch")
  -r, --repl                  Compile the source files, then start a read-eval-print loop instead of running main
      --sandbox string        Directory a running program's file opcodes are confined to. Program paths must be relative and stay inside it. Defaults to the working directory.
      --stack-size string     Stack size of the CX virtual machine, in the units of -heap-initial. Also -ss.
      --trace string          Append every host command of the run and every osproc run, with its time and, for a file the run writes, the content before and after, to this file in the text form of t1-cx-runtime-hosttrace. Off by default, and then nothing is traced.
  -v, --version               Print the CX version and exit
```

## Global Flags

```
      --jq string            filter JSON output through a jq/gojq expression (implies --json)
      --json[=true|false]    print output as JSON
      --shape[=true|false]   print the output schema skeleton (zero values, all fields) instead of data
      --tui[=true|false]     browse commands and help interactively
```

---
_Generated by `skywire doc` — do not edit by hand._
