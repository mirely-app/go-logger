package logger

import (
	"os"
	"path/filepath"
	"testing"
)

func TestJSONLogsWrittenAndReadWithFilters(t *testing.T) {
	_ = Close()

	dir := t.TempDir()
	if err := InitLogger(true, dir, true); err != nil {
		t.Fatalf("InitLogger() error = %v", err)
	}

	testLog := NewLogger("ReaderTest")
	testLog.Info("alpha")
	testLog.Warnf("beta %d", 2)
	testLog.Debug("gamma")

	if err := Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	if _, err := os.Lstat(filepath.Join(dir, latestJSONName)); err != nil {
		t.Fatalf("latest json log was not created: %v", err)
	}

	result, err := ReadLogs(dir, LogFilter{
		Levels:  []string{"warn"},
		Modules: []string{"ReaderTest"},
		Limit:   1,
	})
	if err != nil {
		t.Fatalf("ReadLogs() error = %v", err)
	}
	if !result.Available {
		t.Fatalf("ReadLogs() Available = false, reason = %q", result.UnavailableReason)
	}
	if !result.FullyCovered {
		t.Fatalf("ReadLogs() FullyCovered = false, gaps = %v", result.UnavailableRanges)
	}
	if result.Total != 1 || len(result.Entries) != 1 {
		t.Fatalf("ReadLogs() returned total=%d len=%d, want 1/1", result.Total, len(result.Entries))
	}
	if result.Entries[0].Level != "WARN" {
		t.Fatalf("entry level = %q, want WARN", result.Entries[0].Level)
	}
	if result.Entries[0].Module != "ReaderTest" {
		t.Fatalf("entry module = %q, want ReaderTest", result.Entries[0].Module)
	}
	if result.Entries[0].Message != "beta 2" {
		t.Fatalf("entry message = %q, want beta 2", result.Entries[0].Message)
	}
}

func TestReadLogsPaginationAndDisabledState(t *testing.T) {
	_ = Close()

	disabled, err := ReadLogs("", LogFilter{})
	if err != nil {
		t.Fatalf("ReadLogs(disabled) error = %v", err)
	}
	if disabled.Available {
		t.Fatal("ReadLogs(disabled) Available = true, want false")
	}

	dir := t.TempDir()
	if err := InitLogger(true, dir, true); err != nil {
		t.Fatalf("InitLogger() error = %v", err)
	}

	testLog := NewLogger("PageTest")
	testLog.Info("one")
	testLog.Info("two")
	testLog.Info("three")

	if err := Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	page, err := ReadLogs(dir, LogFilter{
		Modules: []string{"PageTest"},
		Limit:   2,
		Offset:  1,
	})
	if err != nil {
		t.Fatalf("ReadLogs(page) error = %v", err)
	}
	if page.Total != 3 {
		t.Fatalf("page.Total = %d, want 3", page.Total)
	}
	if len(page.Entries) != 2 {
		t.Fatalf("len(page.Entries) = %d, want 2", len(page.Entries))
	}
	if page.Entries[0].Message != "two" || page.Entries[1].Message != "three" {
		t.Fatalf("page entries = %q, %q; want two, three", page.Entries[0].Message, page.Entries[1].Message)
	}
	if page.HasMore {
		t.Fatal("page.HasMore = true, want false")
	}
}

func TestInitLoggerReconfiguresActiveLogger(t *testing.T) {
	_ = Close()

	firstDir := t.TempDir()
	secondDir := t.TempDir()

	if err := InitLogger(true, firstDir, true); err != nil {
		t.Fatalf("InitLogger(first) error = %v", err)
	}
	testLog := NewLogger("ReconfigureTest")
	testLog.Info("first")

	if err := InitLogger(true, secondDir, true); err != nil {
		t.Fatalf("InitLogger(second) error = %v", err)
	}
	testLog.Info("second")

	if err := Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	first, err := ReadLogs(firstDir, LogFilter{Modules: []string{"ReconfigureTest"}})
	if err != nil {
		t.Fatalf("ReadLogs(first) error = %v", err)
	}
	if first.Total != 1 || len(first.Entries) != 1 || first.Entries[0].Message != "first" {
		t.Fatalf("first log entries = total %d, entries %#v; want one first entry", first.Total, first.Entries)
	}

	second, err := ReadLogs(secondDir, LogFilter{Modules: []string{"ReconfigureTest"}})
	if err != nil {
		t.Fatalf("ReadLogs(second) error = %v", err)
	}
	if second.Total != 1 || len(second.Entries) != 1 || second.Entries[0].Message != "second" {
		t.Fatalf("second log entries = total %d, entries %#v; want one second entry", second.Total, second.Entries)
	}
}
