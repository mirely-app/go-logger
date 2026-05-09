package logger

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap/buffer"
	"go.uber.org/zap/zapcore"
)

var bufPool = buffer.NewPool()

type prettyEncoderConfig struct {
	noColor          bool
	forFile          bool
	timeLoc          *time.Location
	showCallerForAll bool
}

type prettyEncoder struct {
	zapcore.Encoder
	cfg prettyEncoderConfig
}

func newPrettyEncoder(cfg prettyEncoderConfig) zapcore.Encoder {
	base := zapcore.NewConsoleEncoder(zapcore.EncoderConfig{})
	return &prettyEncoder{Encoder: base, cfg: cfg}
}

func (e *prettyEncoder) Clone() zapcore.Encoder {
	return &prettyEncoder{Encoder: e.Encoder.Clone(), cfg: e.cfg}
}

func (e *prettyEncoder) EncodeEntry(ent zapcore.Entry, fields []zapcore.Field) (*buffer.Buffer, error) {
	buf := bufPool.Get()

	module, rest := extractModuleField(fields)
	module = strings.TrimSpace(module)
	if module == "" {
		module = "-"
	}

	t := ent.Time
	if e.cfg.timeLoc != nil {
		t = ent.Time.In(e.cfg.timeLoc)
	}
	timeText := t.Format("2006-01-02 15:04:05.000")
	levelText := strings.ToUpper(ent.Level.String())

	colorEnabled := !e.cfg.noColor && !e.cfg.forFile
	lvlColor := levelColor(ent.Level)
	modColor := ansiYellow
	moduleToken := "[" + module + "]"

	if ent.Level >= zapcore.ErrorLevel {
		// ERROR is rendered in a dedicated block format:
		//   header line with time/module/level/caller
		//   chain lines without left indentation
		e.encodeErrorEntry(buf, ent, timeText, moduleToken, levelText, colorEnabled, modColor, lvlColor)
		return buf, nil
	}

	messageLines := splitMessageLines(ent.Message)
	suffix := e.renderSuffix(ent, rest)

	e.appendFirstPrefix(buf, timeText, moduleToken, levelText, colorEnabled, modColor, lvlColor)
	buf.AppendString(paint(colorEnabled, lvlColor, messageLines[0]))

	if len(messageLines) == 1 {
		if suffix != "" {
			buf.AppendString(paint(colorEnabled, lvlColor, suffix))
		}
		buf.AppendByte('\n')
		return buf, nil
	}

	for i := 1; i < len(messageLines); i++ {
		buf.AppendByte('\n')
		e.appendContinuationPrefix(buf, timeText, moduleToken, levelText, colorEnabled, modColor, lvlColor)
		buf.AppendString(paint(colorEnabled, lvlColor, messageLines[i]))
		if i == len(messageLines)-1 && suffix != "" {
			buf.AppendString(paint(colorEnabled, lvlColor, suffix))
		}
	}

	buf.AppendByte('\n')
	return buf, nil
}

func (e *prettyEncoder) encodeErrorEntry(
	buf *buffer.Buffer,
	ent zapcore.Entry,
	timeText string,
	moduleToken string,
	levelText string,
	colorEnabled bool,
	modColor string,
	lvlColor string,
) {
	e.appendErrorPrefix(buf, timeText, moduleToken, levelText, colorEnabled, modColor, lvlColor)

	caller := "untraced"
	if ent.Caller.Defined {
		caller = ent.Caller.TrimmedPath()
	}
	buf.AppendString(paint(colorEnabled, lvlColor, "@ "+caller))

	lines := splitMessageLines(ent.Message)
	if len(lines) == 1 && lines[0] == "" {
		buf.AppendByte('\n')
		return
	}

	for _, line := range lines {
		buf.AppendByte('\n')
		buf.AppendString(paint(colorEnabled, lvlColor, line))
	}

	buf.AppendByte('\n')
}

func (e *prettyEncoder) appendFirstPrefix(buf *buffer.Buffer, timeText, moduleToken, levelText string, colorEnabled bool, modColor, lvlColor string) {
	buf.AppendString(paint(colorEnabled, ansiDim, timeText))
	buf.AppendByte(' ')
	buf.AppendString(paint(colorEnabled, modColor, moduleToken))
	buf.AppendByte(' ')
	buf.AppendString(paint(colorEnabled, lvlColor, levelText))
	buf.AppendString(paint(colorEnabled, ansiDim, " - "))
}

func (e *prettyEncoder) appendErrorPrefix(buf *buffer.Buffer, timeText, moduleToken, levelText string, colorEnabled bool, modColor, lvlColor string) {
	buf.AppendString(paint(colorEnabled, ansiDim, timeText))
	buf.AppendByte(' ')
	buf.AppendString(paint(colorEnabled, modColor, moduleToken))
	buf.AppendByte(' ')
	buf.AppendString(paint(colorEnabled, lvlColor, levelText))
	buf.AppendByte(' ')
}

func (e *prettyEncoder) appendContinuationPrefix(buf *buffer.Buffer, timeText, moduleToken, levelText string, colorEnabled bool, modColor, lvlColor string) {
	buf.AppendString(strings.Repeat(" ", len(timeText)))
	buf.AppendByte(' ')
	buf.AppendString(paint(colorEnabled, modColor, moduleToken))
	buf.AppendByte(' ')
	buf.AppendString(strings.Repeat(" ", len(levelText)))
	buf.AppendByte(' ')
	buf.AppendString(paint(colorEnabled, lvlColor, "| "))
}

func (e *prettyEncoder) renderSuffix(ent zapcore.Entry, fields []zapcore.Field) string {
	parts := make([]string, 0, 2)

	if ent.Caller.Defined && e.cfg.showCallerForAll {
		parts = append(parts, "@ "+shortCaller(ent.Caller))
	}

	if f := formatFields(fields); f != "" {
		parts = append(parts, f)
	}

	if len(parts) == 0 {
		return ""
	}
	return "  " + strings.Join(parts, "  ")
}

func extractModuleField(fields []zapcore.Field) (string, []zapcore.Field) {
	module := "-"
	rest := make([]zapcore.Field, 0, len(fields))

	for _, field := range fields {
		if field.Key == "mod" {
			if field.Type == zapcore.StringType {
				module = field.String
				continue
			}

			moe := zapcore.NewMapObjectEncoder()
			field.AddTo(moe)
			if raw, ok := moe.Fields["mod"]; ok {
				module = fmt.Sprint(raw)
				continue
			}
		}
		rest = append(rest, field)
	}

	return module, rest
}

func splitMessageLines(msg string) []string {
	if msg == "" {
		return []string{""}
	}
	msg = strings.ReplaceAll(msg, "\r\n", "\n")
	lines := strings.Split(msg, "\n")
	for len(lines) > 1 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return []string{""}
	}
	return lines
}

func formatFields(fields []zapcore.Field) string {
	if len(fields) == 0 {
		return ""
	}

	moe := zapcore.NewMapObjectEncoder()
	for _, field := range fields {
		field.AddTo(moe)
	}
	if len(moe.Fields) == 0 {
		return ""
	}

	keys := make([]string, 0, len(moe.Fields))
	for key := range moe.Fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var b strings.Builder
	b.Grow(len(keys) * 12)
	b.WriteByte('{')
	for i, key := range keys {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(key)
		b.WriteByte('=')
		b.WriteString(stringifyFieldValue(moe.Fields[key]))
	}
	b.WriteByte('}')
	return b.String()
}

func stringifyFieldValue(v any) string {
	switch value := v.(type) {
	case nil:
		return "null"
	case string:
		return strconv.Quote(value)
	case []byte:
		return "0x" + hex.EncodeToString(value)
	case error:
		return strconv.Quote(value.Error())
	default:
		if b, err := json.Marshal(value); err == nil {
			return string(b)
		}
		return strconv.Quote(fmt.Sprint(value))
	}
}

func shortCaller(caller zapcore.EntryCaller) string {
	if !caller.Defined {
		return "?:0"
	}
	return filepath.Base(caller.File) + ":" + strconv.Itoa(caller.Line)
}
