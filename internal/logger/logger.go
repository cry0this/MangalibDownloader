package logger

import (
	"fmt"
	"os"

	"github.com/sirupsen/logrus"
)

func NewLogger(debug bool, logFile string) (*logrus.Logger, error) {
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

	f, err := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0666)
	if err != nil {
		return nil, fmt.Errorf("error opening file: %v", err)
	}

	logger.SetOutput(f)

	return logger, nil
}
