package logger

import (
	"fmt"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
)

type XError struct {
	Mod   string
	Msg   string
	Where string
	Cause error
}

// Error returns one-line representation of XError with optional cause.
func (e *XError) Error() string {
	if e == nil {
		return "<nil *logger.XError>"
	}
	if e.Cause == nil {
		return fmt.Sprintf("[%s] %s (%s)", e.Mod, e.Msg, e.Where)
	}
	return fmt.Sprintf("[%s] %s: %v (%s)", e.Mod, e.Msg, e.Cause, e.Where)
}

// Unwrap exposes nested cause to errors.Unwrap/errors.Is/errors.As.
func (e *XError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// New creates an XError without cause and captures the caller position.
func New(mod, msg string) *XError {
	return newWithSkip(mod, msg, 3)
}

// Newf creates an XError with a formatted message and captures the caller position.
func Newf(mod, format string, args ...any) *XError {
	return newWithSkip(mod, fmt.Sprintf(format, args...), 3)
}

// CreateError creates an XError without cause and captures the caller position.
func CreateError(mod, msg string) *XError {
	return newWithSkip(mod, msg, 3)
}

// CreateErrorf creates an XError with a formatted message and captures the caller position.
func CreateErrorf(mod, format string, args ...any) *XError {
	return newWithSkip(mod, fmt.Sprintf(format, args...), 3)
}

// Wrap creates an XError with cause and captures the caller position.
// Nil and typed-nil causes are normalized to XError without cause.
// Non-error values, for example values returned by recover(), are wrapped safely.
func Wrap(mod, msg string, cause any) *XError {
	return wrapWithSkip(mod, msg, cause, 3)
}

// Wrapf creates an XError with cause and a formatted message, then captures the caller position.
// Nil and typed-nil causes are normalized to XError without cause.
func Wrapf(mod, format string, cause any, args ...any) *XError {
	return wrapWithSkip(mod, fmt.Sprintf(format, args...), cause, 3)
}

// IsXError reports whether err is an XError or wraps one.
func IsXError(err error) bool {
	xe, ok := AsXError(err)
	return ok && xe != nil
}

// AsXError returns the first XError found in err's unwrap chain.
func AsXError(err error) (*XError, bool) {
	if err == nil {
		return nil, false
	}

	stack := []error{err}
	for depth := 0; len(stack) > 0 && depth < 128; depth++ {
		n := len(stack) - 1
		current := stack[n]
		stack = stack[:n]
		if current == nil {
			continue
		}

		if xe, ok := current.(*XError); ok && xe != nil {
			return xe, true
		}

		if causes, ok := safeUnwrapMany(current); ok {
			for i := len(causes) - 1; i >= 0; i-- {
				if causes[i] != nil {
					stack = append(stack, causes[i])
				}
			}
			continue
		}

		if cause, ok := safeUnwrapOne(current); ok && cause != nil {
			stack = append(stack, cause)
		}
	}

	return nil, false
}

func newWithSkip(mod, msg string, skip int) *XError {
	mod = strings.TrimSpace(mod)
	if mod == "" {
		mod = defaultModule
	}
	return &XError{
		Mod:   mod,
		Msg:   msg,
		Where: callerInfo(skip),
	}
}

func wrapWithSkip(mod, msg string, cause any, skip int) *XError {
	mod = strings.TrimSpace(mod)
	if mod == "" {
		mod = defaultModule
	}

	causeErr := anyToError(cause)

	// Keep wrap chain readable even when caller accidentally passes nil/typed-nil error.
	// This avoids returning a nil *XError that later becomes a typed-nil `error`.
	if isNilError(causeErr) {
		return &XError{
			Mod:   mod,
			Msg:   msg,
			Where: callerInfo(skip),
		}
	}

	return &XError{
		Mod:   mod,
		Msg:   msg,
		Where: callerInfo(skip),
		Cause: causeErr,
	}
}

// FormatChain flattens wrapped errors into ordered human-readable lines.
// XError entries include their module and source location; unknown errors include their type.
func FormatChain(err error) []string {
	if err == nil {
		return nil
	}

	lines := make([]string, 0, 4)
	stack := []error{err}

	for len(stack) > 0 {
		n := len(stack) - 1
		current := stack[n]
		stack = stack[:n]
		if current == nil {
			continue
		}

		idx := len(lines)
		if xe, ok := current.(*XError); ok {
			if xe == nil {
				lines = append(lines, fmt.Sprintf("%d) <nil *logger.XError> @ %s", idx, errorTypeString(current)))
				continue
			}
			lines = append(lines, formatXErrorLine(idx, xe, current))
		} else {
			lines = append(lines, fmt.Sprintf("%d) %s @ %s", idx, safeOwnErrorString(current), errorTypeString(current)))
		}

		if causes, ok := safeUnwrapMany(current); ok {
			for i := len(causes) - 1; i >= 0; i-- {
				if causes[i] != nil {
					stack = append(stack, causes[i])
				}
			}
			continue
		}

		if cause, ok := safeUnwrapOne(current); ok && cause != nil {
			stack = append(stack, cause)
		}
	}

	return lines
}

func safeOwnErrorString(err error) string {
	msg := safeErrorString(err)
	cause, ok := safeUnwrapOne(err)
	if !ok || cause == nil {
		return msg
	}
	return trimWrappedCause(msg, safeErrorString(cause))
}

func safeErrorString(err error) (msg string) {
	if err == nil {
		return "<nil>"
	}

	defer func() {
		if recovered := recover(); recovered != nil {
			msg = fmt.Sprintf("<panic in Error() for %T>", err)
		}
	}()

	return err.Error()
}

func trimWrappedCause(msg, cause string) string {
	cause = strings.TrimSpace(cause)
	if msg == "" || cause == "" {
		return msg
	}

	suffix := ": " + cause
	if strings.HasSuffix(msg, suffix) {
		return strings.TrimSuffix(msg, suffix)
	}

	trimmedMsg := strings.TrimSpace(msg)
	if !strings.HasSuffix(trimmedMsg, cause) {
		return msg
	}

	withoutCause := strings.TrimSpace(strings.TrimSuffix(trimmedMsg, cause))
	if strings.HasSuffix(withoutCause, ":") {
		return strings.TrimSpace(strings.TrimSuffix(withoutCause, ":"))
	}
	return msg
}

func safeUnwrapOne(err error) (next error, ok bool) {
	unwrapOne, ok := err.(interface{ Unwrap() error })
	if !ok {
		return nil, false
	}

	defer func() {
		if recover() != nil {
			next = nil
			ok = false
		}
	}()

	return unwrapOne.Unwrap(), true
}

func safeUnwrapMany(err error) (causes []error, ok bool) {
	unwrapMany, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return nil, false
	}

	defer func() {
		if recover() != nil {
			causes = nil
			ok = false
		}
	}()

	return unwrapMany.Unwrap(), true
}

func callerInfo(skip int) string {
	pc, file, line, ok := runtime.Caller(skip)
	if !ok {
		return "?:0 ?"
	}

	name := "?"
	if fn := runtime.FuncForPC(pc); fn != nil {
		name = shortFunc(fn.Name())
	}

	return fmt.Sprintf("%s:%d %s", filepath.Base(file), line, name)
}

func shortFunc(full string) string {
	if idx := strings.LastIndex(full, "/"); idx >= 0 && idx+1 < len(full) {
		return full[idx+1:]
	}
	return full
}

func formatXErrorLine(idx int, xe *XError, source error) string {
	mod := strings.TrimSpace(xe.Mod)
	if mod == "" {
		mod = defaultModule
	}

	where := strings.TrimSpace(xe.Where)
	msg := xe.Msg
	if where == "" {
		return fmt.Sprintf("%d) [%s] %s @ %s", idx, mod, msg, errorTypeString(source))
	}

	fileLine, funcName, ok := strings.Cut(where, " ")
	fileLine = strings.TrimSpace(fileLine)
	funcName = strings.TrimSpace(funcName)
	if !ok || fileLine == "" || funcName == "" || fileLine == "?:0" || funcName == "?" {
		return fmt.Sprintf("%d) [%s] %s @ %s", idx, mod, msg, errorTypeString(source))
	}

	return fmt.Sprintf("%d) [%s] %s @ %s (%s)", idx, mod, msg, funcName, fileLine)
}

func errorTypeString(err error) string {
	if err == nil {
		return "<nil>"
	}
	if wrapped, ok := err.(*wrappedValueError); ok {
		return wrapped.typeString()
	}
	return fmt.Sprintf("%T", err)
}

type wrappedValueError struct {
	value any
}

func (e *wrappedValueError) Error() string {
	return safeValueString(e.value)
}

func (e *wrappedValueError) typeString() string {
	if e == nil || isNilAny(e.value) {
		return "<nil>"
	}
	return fmt.Sprintf("%T", e.value)
}

func anyToError(value any) error {
	if isNilAny(value) {
		return nil
	}
	if err, ok := value.(error); ok {
		if isNilError(err) {
			return nil
		}
		return err
	}
	return &wrappedValueError{value: value}
}

func safeValueString(value any) (msg string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			msg = fmt.Sprintf("<panic formatting %T>", value)
		}
	}()

	switch v := value.(type) {
	case string:
		return v
	case fmt.Stringer:
		return v.String()
	default:
		return fmt.Sprint(value)
	}
}

func isNilError(err error) bool {
	if err == nil {
		return true
	}

	v := reflect.ValueOf(err)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

func isNilAny(value any) bool {
	if value == nil {
		return true
	}

	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}
