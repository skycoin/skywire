// Package log pkg/cxo/node/log/log.go c2-net-cxo
package log

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
)

// defaults
const (
	Prefix string = ""      // default prefix
	Debug  bool   = false   // don't show debug logs by default
	All    Pin    = ^Pin(0) // default Debug pins (all pins)
	No     Pin    = 0       // no pins
)

// A Pin of a debug log
type Pin uint

// A Config represents configuration for logger
type Config struct {
	Prefix string    // log prefix
	Debug  bool      // show debug logs
	Pins   Pin       // debug pins
	Output io.Writer // provide an output
	// DebugIf, when set, is asked on every debug line, so debug output can be
	// turned on and off while the logger runs; Debug is then ignored.
	DebugIf func() bool
}

// NewConfig returns Config with default values
func NewConfig() (c Config) {
	c.Prefix = Prefix
	c.Debug = Debug
	c.Pins = All
	return
}

// FromFlags registers -log-prefix, -debug and -debug-pins, so call flag.Parse afterwards.
// Without -debug the pins are No.
func (c *Config) FromFlags() {

	flag.StringVar(&c.Prefix,
		"log-prefix",
		c.Prefix,
		"provide log-prefix")

	flag.BoolVar(&c.Debug,
		"debug",
		c.Debug,
		"print debug logs")

	var pins uint

	flag.UintVar(&pins,
		"debug-pins",
		uint(c.Pins),
		"debug pins (default all)")

	c.Pins = Pin(pins)
}

// Logger is like log.Logger with Debug methods. A debug message prints only if its Pin
// ANDed with the configured Pins is non-zero, and Config.Debug turns them all off.
type Logger interface {
	// Pins of the Logger
	Pins() Pin

	SetPrefix(string)    // set prefix of underlying log.Logger
	SetFlags(int)        // set Flags of undelrying log.Logger
	SetOutput(io.Writer) // set Output of underlying log.Logger

	Print(...any)          //
	Println(...any)        //
	Printf(string, ...any) //

	Panic(...any)          //
	Panicln(...any)        //
	Panicf(string, ...any) //

	Fatal(...any)          //
	Fatalln(...any)        //
	Fatalf(string, ...any) //

	Debug(pin Pin, args ...any)                 //
	Debugln(pin Pin, args ...any)               //
	Debugf(pin Pin, format string, args ...any) //

	Error(err error, args ...any)
	Errorln(err error, args ...any)
	Errorf(err error, format string, args ...any)
}

type logger struct {
	*log.Logger
	pins Pin
	on   func() bool
}

func (l *logger) debugOn(pin Pin) bool {
	return pin&l.pins != 0 && (l.on == nil || l.on())
}

// NewLogger create new Logger using given Config.
// By default flags of the Logger is log.Lshortfile|log.Ltime
func NewLogger(c Config) Logger {
	if c.Debug == false && c.DebugIf == nil { //nolint:staticcheck
		c.Pins = No // don't show debug logs
	}
	if c.Output == nil {
		c.Output = os.Stderr
	}
	return &logger{
		Logger: log.New(c.Output, c.Prefix, log.Lshortfile|log.Ltime),
		pins:   c.Pins,
		on:     c.DebugIf,
	}
}

func (l *logger) Debug(pin Pin, args ...any) {
	if l.debugOn(pin) {
		args = append([]any{"[DBG] "}, args...)
		l.Output(2, fmt.Sprint(args...)) //nolint:errcheck,gosec
	}
}

func (l *logger) Debugln(pin Pin, args ...any) {
	if l.debugOn(pin) {
		args = append([]any{"[DBG]"}, args...)
		l.Output(2, fmt.Sprintln(args...)) //nolint:errcheck,gosec
	}
}

func (l *logger) Debugf(pin Pin, format string, args ...any) {
	if l.debugOn(pin) {
		format = "[DBG] " + format
		l.Output(2, fmt.Sprintf(format, args...)) //nolint:errcheck,gosec
	}
}

func (l *logger) Error(err error, args ...any) {
	errArgs := []any{
		"[ERR] ",
		fmt.Sprintf("err=%s ", err),
	}
	l.Output(2, fmt.Sprint(append(errArgs, args...))) //nolint:errcheck,gosec
}

func (l *logger) Errorln(err error, args ...any) {
	errArgs := []any{
		"[ERR] ",
		fmt.Sprintf("err=%s ", err),
	}
	l.Output(2, fmt.Sprint(append(errArgs, args...))) //nolint:errcheck,gosec
}

func (l *logger) Errorf(err error, format string, args ...any) {
	format = "[ERR] " + fmt.Sprintf("err=%s ", err) + format
	l.Output(2, fmt.Sprintf(format, args...)) //nolint:errcheck,gosec
}

func (l *logger) Pins() Pin {
	return l.pins
}
