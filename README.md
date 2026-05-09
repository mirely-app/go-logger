<p style="color: red;"><strong>AI SLOP WARNING:</strong> this code was written entirely by a neural network. It has been reviewed and can be used, but it is not production-ready.</p>

# go-logger

`go-logger` is a small structured logging package used by Mirely services. It wraps `go.uber.org/zap` with module-scoped loggers, readable console output, optional file logging, JSON log files, basic log reading, and a lightweight wrapped error type.

## Status

This package is usable, but it is intentionally published with a clear warning: it is not production-ready. Review the code, test it in your own deployment environment, and decide whether the tradeoffs fit your service before relying on it.

## Features

- Module-scoped loggers with `Debug`, `Info`, `Warn`, and `Error` helpers.
- Buffered logs before initialization.
- Pretty console output with optional ANSI colors.
- Optional per-run file logs:
  - `YYYY-MM-DD_(N).log` for human-readable logs.
  - `YYYY-MM-DD_(N).jsonl` for machine-readable logs.
  - `latest.log` and `latest.jsonl` links when the platform supports links.
  - `sessions.jsonl` with start/end coverage metadata.
- JSON log reading with level, module, time range, search, caller, limit, offset, and descending order filters.
- `XError` with caller location, wrapping, `Unwrap`, `errors.Is`, and `errors.As` support.

## Installation

```sh
go get github.com/mirely-app/go-logger
```

## Basic Usage

```go
package main

import "github.com/mirely-app/go-logger"

var log = logger.NewLogger("Main")

func main() {
	if err := logger.InitLogger(false, "./logs", true); err != nil {
		panic(err)
	}
	defer func() { _ = logger.Close() }()

	log.Info("service started")
	log.Debugf("listening on %s", ":8080")
}
```

## Errors

```go
func loadConfig(path string) error {
	if path == "" {
		return log.CreateError("config path is empty")
	}

	if err := readConfig(path); err != nil {
		return log.Wrapf("failed to read config %q", err, path)
	}
	return nil
}
```

`logger.XError` implements `Unwrap`, so standard Go error inspection works through wrapped causes.

## Reading JSON Logs

```go
result, err := logger.ReadLogs("./logs", logger.LogFilter{
	Levels:  []string{"warn", "error"},
	Modules: []string{"API"},
	Limit:   100,
	Desc:    true,
})
if err != nil {
	return err
}

for _, entry := range result.Entries {
	fmt.Println(entry.Time, entry.Level, entry.Module, entry.Message)
}
```

## Operational Notes

- Call `InitLogger` during application startup.
- Call `Close` during graceful shutdown to flush buffers and write the session end marker.
- Calling `InitLogger` again reconfigures the active logger and closes previous file sinks.
- If `logDir` is empty, file logging is disabled and `ReadLogs("", ...)` reports unavailable file coverage.
- `latest.log` and `latest.jsonl` are created as symlinks when possible, with a hardlink fallback.

## License

No license has been selected yet.
