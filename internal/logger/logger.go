package logger

import (
	"fmt"
	"io"
	"os"

	"github.com/sirupsen/logrus"
)

func newLogger(debug bool) *logrus.Logger {
	logLevel := logrus.InfoLevel
	if debug {
		logLevel = logrus.DebugLevel
	}

	logger := logrus.New()
	logger.SetLevel(logLevel)
	logger.SetFormatter(&logrus.TextFormatter{
		DisableLevelTruncation: true,
		ForceQuote:             true,
		PadLevelText:           true,
		TimestampFormat:        "2006-01-02 15:04:05",
		FullTimestamp:          true,
	})

	return logger
}

// NewLogger creates a logger writing only to the given log file.
// Used by the CLI download command.
func NewLogger(debug bool, logFile string) (*logrus.Logger, error) {
	f, err := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("error opening file: %v", err)
	}

	logger := newLogger(debug)
	logger.SetOutput(f)

	return logger, nil
}

// NewConsoleLogger creates a logger writing to the process streams:
// info and below to stdout, warnings and above to stderr.
// Used by the web server (containers, docker logs).
func NewConsoleLogger(debug bool) (*logrus.Logger, error) {
	logger := newLogger(debug)
	// silence the default output; hooks write to the streams instead
	logger.SetOutput(io.Discard)

	// the stdout hook handles info and below; the stderr hook must not
	// overlap with it (minLevel is exclusive)
	logger.AddHook(&streamHook{formatter: logger.Formatter, maxLevel: logrus.InfoLevel, w: os.Stdout})
	logger.AddHook(&streamHook{formatter: logger.Formatter, minLevel: logrus.WarnLevel, w: os.Stderr})

	return logger, nil
}

// streamHook writes formatted records to a stream filtered by level.
// minLevel is exclusive, maxLevel is inclusive; zero maxLevel means no
// upper bound.
type streamHook struct {
	formatter logrus.Formatter
	minLevel  logrus.Level
	maxLevel  logrus.Level
	w         io.Writer
}

func (h *streamHook) Levels() []logrus.Level {
	return logrus.AllLevels
}

func (h *streamHook) Fire(e *logrus.Entry) error {
	if e.Level <= h.minLevel || e.Level > h.maxLevel {
		return nil
	}

	line, err := h.formatter.Format(e)
	if err != nil {
		return err
	}
	_, err = h.w.Write(line)
	return err
}
