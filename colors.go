package logger

import (
	"go.uber.org/zap/zapcore"
)

const (
	ansiReset  = "\x1b[0m"
	ansiDim    = "\x1b[90m"
	ansiBlue   = "\x1b[34m"
	ansiGreen  = "\x1b[32m"
	ansiYellow = "\x1b[33m"
	ansiRed    = "\x1b[31m"
)

func levelColor(level zapcore.Level) string {
	switch level {
	case zapcore.DebugLevel:
		return ansiBlue
	case zapcore.InfoLevel:
		return ansiGreen
	case zapcore.WarnLevel:
		return ansiYellow
	default:
		return ansiRed
	}
}

func paint(enabled bool, color, text string) string {
	if !enabled || color == "" || text == "" {
		return text
	}
	return color + text + ansiReset
}
