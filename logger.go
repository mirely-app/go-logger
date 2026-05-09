package logger

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

var (
	stateMu       sync.Mutex
	base          *zap.Logger
	closers       []io.Closer
	configured    bool
	buffered      []bufferedLog
	currentLogDir string
)

const defaultModule = "-"

type bufferedLog struct {
	at     time.Time
	level  zapcore.Level
	mod    string
	msg    string
	caller zapcore.EntryCaller
}

const (
	logCallerSkip   = 3
	errorCallerSkip = 3
)

// InitLogger configures the package-wide logger instance.
//
// - noColor disables ANSI colors for console output.
// - logDir enables file logging when not empty.
// - debugEnabled enables DEBUG level and caller suffixes for non-error logs.
func InitLogger(noColor bool, logDir string, debugEnabled bool) error {
	logger, loggerClosers, err := buildZapLogger(noColor, logDir, debugEnabled)
	if err != nil {
		return err
	}

	stateMu.Lock()
	oldLogger := base
	oldClosers := append([]io.Closer(nil), closers...)

	base = logger
	closers = append([]io.Closer(nil), loggerClosers...)
	configured = true
	currentLogDir = normalizeLogDir(logDir)

	pending := append([]bufferedLog(nil), buffered...)
	buffered = buffered[:0]
	for _, item := range pending {
		writeBufferedLocked(base, item)
	}
	stateMu.Unlock()

	if oldLogger == nil && len(oldClosers) == 0 {
		return nil
	}
	return closeLoggerResources(oldLogger, oldClosers)
}

// FlushBuffer flushes all logs accumulated before InitLogger.
// If logger is initialized, it flushes into configured sinks.
// Otherwise it flushes to a temporary default console logger (no file).
func FlushBuffer() error {
	stateMu.Lock()
	if len(buffered) == 0 {
		stateMu.Unlock()
		return nil
	}

	pending := make([]bufferedLog, len(buffered))
	copy(pending, buffered)
	buffered = buffered[:0]

	if configured && base != nil {
		for _, item := range pending {
			writeBufferedLocked(base, item)
		}
		stateMu.Unlock()
		return nil
	}
	stateMu.Unlock()

	tempLogger, tempClosers, err := buildZapLogger(false, "", false)
	if err != nil {
		return err
	}
	for _, item := range pending {
		writeBufferedLocked(tempLogger, item)
	}
	_ = tempLogger.Sync()
	for _, c := range tempClosers {
		_ = c.Close()
	}
	return nil
}

// Sync flushes logger buffers.
func Sync() {
	stateMu.Lock()
	logger := base
	if logger != nil {
		_ = logger.Sync()
	}
	stateMu.Unlock()
}

// Close performs graceful logger shutdown.
func Close() error {
	if err := FlushBuffer(); err != nil {
		return Wrap("Logger", "Failed to flush buffer", err)
	}
	stateMu.Lock()
	logger := base
	localClosers := append([]io.Closer(nil), closers...)
	base = nil
	closers = nil
	configured = false
	currentLogDir = ""
	stateMu.Unlock()

	return closeLoggerResources(logger, localClosers)
}

func closeLoggerResources(logger *zap.Logger, localClosers []io.Closer) error {
	var firstErr error
	if logger != nil {
		if err := logger.Sync(); err != nil && !isIgnorableSyncErr(err) {
			firstErr = err
		}
	}

	for i := len(localClosers) - 1; i >= 0; i-- {
		if localClosers[i] == nil {
			continue
		}
		if err := localClosers[i].Close(); err != nil {
			firstErr = errors.Join(firstErr, err)
		}
	}
	return firstErr
}

func isIgnorableSyncErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "invalid argument")
}

// Logger is a module-scoped logger.
type Logger struct {
	mod string
}

// NewLogger creates logger instance for one module.
func NewLogger(module string) *Logger {
	module = normalizeModule(module)
	return &Logger{
		mod: module,
	}
}

func (l *Logger) Debug(args ...any) {
	logBuffered(zapcore.DebugLevel, l.mod, fmt.Sprint(args...), logCallerSkip)
}
func (l *Logger) Info(args ...any) {
	logBuffered(zapcore.InfoLevel, l.mod, fmt.Sprint(args...), logCallerSkip)
}
func (l *Logger) Warn(args ...any) {
	logBuffered(zapcore.WarnLevel, l.mod, fmt.Sprint(args...), logCallerSkip)
}

func (l *Logger) Debugf(format string, args ...any) {
	logBuffered(zapcore.DebugLevel, l.mod, fmt.Sprintf(format, args...), logCallerSkip)
}
func (l *Logger) Infof(format string, args ...any) {
	logBuffered(zapcore.InfoLevel, l.mod, fmt.Sprintf(format, args...), logCallerSkip)
}
func (l *Logger) Warnf(format string, args ...any) {
	logBuffered(zapcore.WarnLevel, l.mod, fmt.Sprintf(format, args...), logCallerSkip)
}

func (l *Logger) Error(err error) {
	if err == nil {
		return
	}
	logBuffered(zapcore.ErrorLevel, l.mod, strings.Join(FormatChain(err), "\n"), logCallerSkip)
}

func (l *Logger) CreateError(msg string) *XError {
	return newWithSkip(l.mod, msg, errorCallerSkip)
}

func (l *Logger) CreateErrorf(format string, args ...any) *XError {
	return newWithSkip(l.mod, fmt.Sprintf(format, args...), errorCallerSkip)
}

func (l *Logger) Wrap(msg string, cause any) *XError {
	return wrapWithSkip(l.mod, msg, cause, errorCallerSkip)
}

func (l *Logger) Wrapf(format string, cause any, args ...any) *XError {
	return wrapWithSkip(l.mod, fmt.Sprintf(format, args...), cause, errorCallerSkip)
}

func buildZapLogger(noColor bool, logDir string, debugEnabled bool) (*zap.Logger, []io.Closer, error) {
	level := zapcore.InfoLevel
	if debugEnabled {
		level = zapcore.DebugLevel
	}

	consoleCore := zapcore.NewCore(
		newPrettyEncoder(prettyEncoderConfig{
			noColor:          noColor,
			forFile:          false,
			timeLoc:          time.Local,
			showCallerForAll: debugEnabled,
		}),
		zapcore.AddSync(os.Stdout),
		level,
	)

	cores := []zapcore.Core{consoleCore}
	var loggerClosers []io.Closer

	if strings.TrimSpace(logDir) != "" {
		runFiles, err := openRunLogFiles(logDir)
		if err != nil {
			return nil, nil, err
		}
		loggerClosers = append(loggerClosers, runFiles.closers...)

		fileCore := zapcore.NewCore(
			newPrettyEncoder(prettyEncoderConfig{
				noColor:          true,
				forFile:          true,
				timeLoc:          time.Local,
				showCallerForAll: debugEnabled,
			}),
			runFiles.prettyWS,
			level,
		)
		jsonCore := zapcore.NewCore(
			zapcore.NewJSONEncoder(jsonEncoderConfig()),
			runFiles.jsonWS,
			level,
		)
		cores = append(cores, fileCore, jsonCore)
	}

	logger := zap.New(zapcore.NewTee(cores...), zap.AddCaller(), zap.AddCallerSkip(1))
	return logger, loggerClosers, nil
}

func logBuffered(level zapcore.Level, mod, msg string, callerSkip int) {
	item := bufferedLog{
		at:     time.Now(),
		level:  level,
		mod:    normalizeModule(mod),
		msg:    msg,
		caller: captureCaller(callerSkip),
	}

	stateMu.Lock()
	if !configured || base == nil {
		buffered = append(buffered, item)
		stateMu.Unlock()
		return
	}
	writeBufferedLocked(base, item)
	stateMu.Unlock()
}

func writeBufferedLocked(logger *zap.Logger, item bufferedLog) {
	if logger == nil {
		return
	}
	core := logger.Core()
	if !core.Enabled(item.level) {
		return
	}
	_ = core.Write(
		zapcore.Entry{
			Level:   item.level,
			Time:    item.at,
			Message: item.msg,
			Caller:  item.caller,
		},
		[]zapcore.Field{zap.String("mod", item.mod)},
	)
}

func captureCaller(skip int) zapcore.EntryCaller {
	pc, file, line, ok := runtime.Caller(skip)
	if !ok {
		return zapcore.EntryCaller{}
	}
	return zapcore.EntryCaller{
		Defined: true,
		PC:      pc,
		File:    file,
		Line:    line,
	}
}

func normalizeModule(module string) string {
	module = strings.TrimSpace(module)
	if module == "" {
		return defaultModule
	}
	return module
}

func normalizeLogDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return dir
	}
	return abs
}

func jsonEncoderConfig() zapcore.EncoderConfig {
	return zapcore.EncoderConfig{
		TimeKey:        "time",
		LevelKey:       "level",
		NameKey:        "",
		CallerKey:      "caller",
		FunctionKey:    "",
		MessageKey:     "message",
		StacktraceKey:  "",
		LineEnding:     zapcore.DefaultLineEnding,
		EncodeLevel:    zapcore.CapitalLevelEncoder,
		EncodeTime:     zapcore.RFC3339NanoTimeEncoder,
		EncodeDuration: zapcore.StringDurationEncoder,
		EncodeCaller:   zapcore.ShortCallerEncoder,
	}
}
