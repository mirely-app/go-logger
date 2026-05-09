package logger

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"syscall"
	"testing"
)

func TestFormatChainTrimsWrappedCauseFromUnknownErrors(t *testing.T) {
	pathErr := &fs.PathError{
		Op:   "open",
		Path: "/etc/mirely.toml",
		Err:  syscall.EACCES,
	}
	wrapped := fmt.Errorf("Failed to write template file: %w", pathErr)
	err := Wrap("Main", `Failed to read config "/etc/mirely.toml"`, wrapped)

	lines := FormatChain(err)
	if len(lines) != 4 {
		t.Fatalf("FormatChain returned %d lines, want 4:\n%v", len(lines), lines)
	}

	want := []string{
		`1) Failed to write template file @ *fmt.wrapError`,
		`2) open /etc/mirely.toml @ *fs.PathError`,
		`3) permission denied @ syscall.Errno`,
	}
	for i, line := range want {
		if lines[i+1] != line {
			t.Fatalf("line %d = %q, want %q", i+1, lines[i+1], line)
		}
	}
}

func TestWrapAcceptsNonErrorValues(t *testing.T) {
	err := Wrap("API", "panic recovered", "boom")
	if err == nil {
		t.Fatal("expected XError")
	}
	if err.Cause == nil {
		t.Fatal("expected wrapped cause")
	}

	lines := FormatChain(err)
	if len(lines) != 2 {
		t.Fatalf("FormatChain returned %d lines, want 2:\n%v", len(lines), lines)
	}
	if !strings.Contains(lines[1], "boom @ string") {
		t.Fatalf("line 1 = %q, want string panic value", lines[1])
	}
}

func TestIsXErrorFindsWrappedXError(t *testing.T) {
	root := New("API", "root")
	wrapped := fmt.Errorf("stdlib wrap: %w", root)

	if !IsXError(wrapped) {
		t.Fatal("expected wrapped XError to be detected")
	}

	xe, ok := AsXError(wrapped)
	if !ok || xe != root {
		t.Fatalf("AsXError returned %#v, %v; want original XError", xe, ok)
	}
}

func TestIsXErrorFindsJoinedXError(t *testing.T) {
	root := New("API", "root")
	joined := errors.Join(errors.New("plain"), fmt.Errorf("nested: %w", root))

	if !IsXError(joined) {
		t.Fatal("expected joined XError to be detected")
	}
}

func TestNilXErrorIsSafe(t *testing.T) {
	var err *XError
	if got := err.Error(); got != "<nil *logger.XError>" {
		t.Fatalf("nil XError Error() = %q", got)
	}
	if err.Unwrap() != nil {
		t.Fatal("expected nil unwrap")
	}
}
