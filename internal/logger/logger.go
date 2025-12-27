package logger

import (
	"github.com/sirupsen/logrus"
)

func NewLogger(debug bool) (*logrus.Logger, error) {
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

	return logger, nil
}
