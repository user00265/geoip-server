// Package logging installs this server's process-wide logrus configuration.
package logging

import (
	"io"
	"os"
	"strings"

	log "github.com/sirupsen/logrus"
)

// Setup installs the compact "Jan 02 15:04:05.000 LVL message" formatter,
// routes entries to stdout or stderr by level, and applies the level named by
// LOGLEVEL (warn when empty or unrecognized).
//
// Call it exactly once, from main. Registering hooks from package init
// functions instead would duplicate every line they cover: logrus keeps a
// single global logger, so each participating package adds another copy.
func Setup(level string) {
	log.SetFormatter(&formatter{color: isTerminal(os.Stdout)})
	// Entries reach their stream through hooks, so the logger's own output is
	// discarded. Writing errors to stdout as well would print each one twice
	// wherever both streams are captured together, as they are under Docker.
	log.SetOutput(io.Discard)
	log.AddHook(&writerHook{out: os.Stdout, levels: routineLevels})
	log.AddHook(&writerHook{out: os.Stderr, levels: failureLevels})
	log.SetLevel(ParseLevel(level))
}

// ParseLevel maps a LOGLEVEL value to a logrus level, defaulting to warn for
// empty or unrecognized input.
func ParseLevel(level string) log.Level {
	lvl, err := log.ParseLevel(strings.ToLower(strings.TrimSpace(level)))
	if err != nil {
		return log.WarnLevel
	}
	return lvl
}

// formatter renders entries as "Jan 02 15:04:05.000 LVL message", with the
// level abbreviated to three letters and optionally colorized.
type formatter struct {
	color bool
}

func (f *formatter) Format(entry *log.Entry) ([]byte, error) {
	abbrev, color := levelStyle(entry.Level)
	line := entry.Time.Format("Jan 02 15:04:05.000") + " "
	if f.color {
		line += color + abbrev + "\033[0m"
	} else {
		line += abbrev
	}
	return []byte(line + " " + entry.Message + "\n"), nil
}

// levelStyle returns the three-letter abbreviation and ANSI color for a level.
func levelStyle(level log.Level) (abbrev, color string) {
	switch level {
	case log.TraceLevel:
		return "TRC", "\033[34m" // blue
	case log.DebugLevel:
		return "DBG", "\033[36m" // cyan
	case log.InfoLevel:
		return "NOT", "\033[32m" // green
	case log.WarnLevel:
		return "WRN", "\033[33m" // yellow
	case log.ErrorLevel:
		return "ERR", "\033[31m" // red
	case log.FatalLevel:
		return "CRT", "\033[35m" // magenta
	case log.PanicLevel:
		return "PAN", "\033[41m\033[97m" // white on red
	default:
		return strings.ToUpper(level.String()), ""
	}
}

// Levels an entry can be routed to. Failures go to stderr so operators piping
// stdout to a file still see them on the console.
var (
	failureLevels = []log.Level{log.PanicLevel, log.FatalLevel, log.ErrorLevel}
	routineLevels = []log.Level{log.WarnLevel, log.InfoLevel, log.DebugLevel, log.TraceLevel}
)

// writerHook sends the levels it covers to one stream.
type writerHook struct {
	out    io.Writer
	levels []log.Level
}

func (h *writerHook) Levels() []log.Level {
	return h.levels
}

func (h *writerHook) Fire(entry *log.Entry) error {
	line, err := entry.String()
	if err != nil {
		return nil //nolint:nilerr // a hook that cannot format an entry must not break logging
	}
	_, _ = io.WriteString(h.out, line)
	return nil
}

// isTerminal reports whether f is attached to a character device, which is the
// stdlib-only way to avoid emitting ANSI escapes into pipes and log files.
func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}
