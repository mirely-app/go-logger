package logger

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultReadLimit = 100
	maxReadLimit     = 1000
)

// LogFilter describes filters and pagination for JSON log reads.
type LogFilter struct {
	From    time.Time
	To      time.Time
	Levels  []string
	Modules []string
	Search  string
	Caller  string
	Limit   int
	Offset  int
	Desc    bool
}

// LogEntry is one parsed JSON log line.
type LogEntry struct {
	Time    time.Time `json:"time"`
	Level   string    `json:"level"`
	Module  string    `json:"module"`
	Message string    `json:"message"`
	Caller  string    `json:"caller,omitempty"`
	File    string    `json:"file,omitempty"`
}

// LogCoverage describes a period where file logging is known to have been active.
type LogCoverage struct {
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	LogFile  string    `json:"log_file,omitempty"`
	JSONFile string    `json:"json_file,omitempty"`
}

// LogTimeRange describes a requested time range with no known file-log coverage.
type LogTimeRange struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// LogReadResult contains filtered entries and availability metadata.
type LogReadResult struct {
	Entries           []LogEntry     `json:"entries"`
	Total             int            `json:"total"`
	Limit             int            `json:"limit"`
	Offset            int            `json:"offset"`
	HasMore           bool           `json:"has_more"`
	Skipped           int            `json:"skipped"`
	Available         bool           `json:"available"`
	FullyCovered      bool           `json:"fully_covered"`
	UnavailableReason string         `json:"unavailable_reason,omitempty"`
	Coverage          []LogCoverage  `json:"coverage,omitempty"`
	UnavailableRanges []LogTimeRange `json:"unavailable_ranges,omitempty"`
}

type rawLogEntry struct {
	Time    time.Time `json:"time"`
	Level   string    `json:"level"`
	Module  string    `json:"mod"`
	Message string    `json:"message"`
	Caller  string    `json:"caller"`
}

type logFileInfo struct {
	name string
	path string
	date string
	run  int
}

// ReadLogs reads JSON logs from logDir. If logDir is empty, it uses the active
// logger directory when file logging is currently enabled.
func ReadLogs(logDir string, filter LogFilter) (*LogReadResult, error) {
	dir := normalizeReadDir(logDir)
	filter = normalizeLogFilter(filter)

	result := &LogReadResult{
		Limit:  filter.Limit,
		Offset: filter.Offset,
	}

	if dir == "" {
		result.Available = false
		result.FullyCovered = false
		result.UnavailableReason = "file logging is disabled"
		return result, nil
	}

	files, err := listJSONLogFiles(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			result.Available = false
			result.FullyCovered = false
			result.UnavailableReason = "log directory does not exist"
			return result, nil
		}
		return nil, err
	}

	coverage, err := readLogCoverage(dir, files)
	if err != nil {
		return nil, err
	}
	result.Coverage = coverage
	result.Available = coverageOverlapsFilter(coverage, filter)
	result.FullyCovered, result.UnavailableRanges = coverageFullyCoversFilter(coverage, filter)
	if !result.Available {
		result.UnavailableReason = "file logging was not active for requested time range"
		if len(coverage) == 0 {
			result.UnavailableReason = "no JSON log files found"
		}
		return result, nil
	}

	matches := make([]LogEntry, 0, min(filter.Limit, 64))
	total := 0
	skipped := 0
	for _, file := range files {
		count, badLines, err := readLogFile(file, filter, func(entry LogEntry) {
			if filter.Desc {
				matches = append(matches, entry)
				return
			}
			if total >= filter.Offset && len(matches) < filter.Limit {
				matches = append(matches, entry)
			}
			total++
		})
		if err != nil {
			return nil, err
		}
		skipped += badLines
		if filter.Desc {
			total += count
			continue
		}
	}

	if filter.Desc {
		reverseEntries(matches)
		total = len(matches)
		start := min(filter.Offset, total)
		end := min(start+filter.Limit, total)
		result.Entries = matches[start:end]
		result.Total = total
		result.HasMore = end < total
	} else {
		result.Entries = matches
		result.Total = total
		result.HasMore = total > filter.Offset+len(matches)
	}
	result.Skipped = skipped
	return result, nil
}

func normalizeReadDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		stateMu.Lock()
		dir = currentLogDir
		stateMu.Unlock()
	}
	return normalizeLogDir(dir)
}

func normalizeLogFilter(filter LogFilter) LogFilter {
	if filter.Limit <= 0 {
		filter.Limit = defaultReadLimit
	}
	if filter.Limit > maxReadLimit {
		filter.Limit = maxReadLimit
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	return filter
}

func listJSONLogFiles(dir string) ([]logFileInfo, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	files := make([]logFileInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		info, ok := parseRunLogName(entry.Name(), jsonLogExt)
		if !ok {
			continue
		}
		info.path = filepath.Join(dir, info.name)
		files = append(files, info)
	}

	sort.Slice(files, func(i, j int) bool {
		if files[i].date != files[j].date {
			return files[i].date < files[j].date
		}
		return files[i].run < files[j].run
	})
	return files, nil
}

func parseRunLogName(name, ext string) (logFileInfo, bool) {
	if !strings.HasSuffix(name, ext) {
		return logFileInfo{}, false
	}

	stem := strings.TrimSuffix(name, ext)
	open := strings.LastIndex(stem, "_(")
	if open < 0 || !strings.HasSuffix(stem, ")") {
		return logFileInfo{}, false
	}

	date := stem[:open]
	rawRun := strings.TrimSuffix(stem[open+2:], ")")
	if _, err := time.ParseInLocation("2006-01-02", date, time.Local); err != nil {
		return logFileInfo{}, false
	}
	run, err := strconv.Atoi(rawRun)
	if err != nil || run <= 0 {
		return logFileInfo{}, false
	}

	return logFileInfo{name: name, date: date, run: run}, true
}

func readLogFile(file logFileInfo, filter LogFilter, emit func(LogEntry)) (int, int, error) {
	f, err := os.Open(file.path)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = f.Close() }()

	levelSet := makeStringSet(filter.Levels, strings.ToUpper)
	moduleSet := makeStringSet(filter.Modules, normalizeModule)
	search := strings.ToLower(strings.TrimSpace(filter.Search))
	caller := strings.ToLower(strings.TrimSpace(filter.Caller))

	count := 0
	skipped := 0
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	for scanner.Scan() {
		var raw rawLogEntry
		if err := json.Unmarshal(scanner.Bytes(), &raw); err != nil {
			skipped++
			continue
		}

		entry := LogEntry{
			Time:    raw.Time,
			Level:   strings.ToUpper(strings.TrimSpace(raw.Level)),
			Module:  normalizeModule(raw.Module),
			Message: raw.Message,
			Caller:  raw.Caller,
			File:    file.name,
		}
		if !matchesLogFilter(entry, filter, levelSet, moduleSet, search, caller) {
			continue
		}

		count++
		emit(entry)
	}
	if err := scanner.Err(); err != nil {
		return count, skipped, err
	}
	return count, skipped, nil
}

func matchesLogFilter(
	entry LogEntry,
	filter LogFilter,
	levelSet map[string]struct{},
	moduleSet map[string]struct{},
	search string,
	caller string,
) bool {
	if !filter.From.IsZero() && entry.Time.Before(filter.From) {
		return false
	}
	if !filter.To.IsZero() && entry.Time.After(filter.To) {
		return false
	}
	if len(levelSet) > 0 {
		if _, ok := levelSet[entry.Level]; !ok {
			return false
		}
	}
	if len(moduleSet) > 0 {
		if _, ok := moduleSet[entry.Module]; !ok {
			return false
		}
	}
	if search != "" {
		haystack := strings.ToLower(entry.Level + "\n" + entry.Module + "\n" + entry.Message + "\n" + entry.Caller)
		if !strings.Contains(haystack, search) {
			return false
		}
	}
	if caller != "" && !strings.Contains(strings.ToLower(entry.Caller), caller) {
		return false
	}
	return true
}

func makeStringSet(values []string, normalize func(string) string) map[string]struct{} {
	if len(values) == 0 {
		return nil
	}

	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			continue
		}
		value = normalize(value)
		set[value] = struct{}{}
	}
	return set
}

func reverseEntries(entries []LogEntry) {
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}
}

func readLogCoverage(dir string, files []logFileInfo) ([]LogCoverage, error) {
	coverage, err := readSessionCoverage(dir)
	if err != nil {
		return nil, err
	}
	coverage = filterCoverageByFiles(coverage, files)
	if len(coverage) > 0 {
		return mergeCoverage(coverage), nil
	}

	coverage = make([]LogCoverage, 0, len(files))
	for _, file := range files {
		item, err := deriveFileCoverage(file)
		if err != nil {
			return nil, err
		}
		if !item.From.IsZero() && !item.To.IsZero() {
			coverage = append(coverage, item)
		}
	}
	return mergeCoverage(coverage), nil
}

func filterCoverageByFiles(coverage []LogCoverage, files []logFileInfo) []LogCoverage {
	if len(coverage) == 0 || len(files) == 0 {
		return nil
	}

	exists := make(map[string]struct{}, len(files))
	for _, file := range files {
		exists[file.name] = struct{}{}
	}

	filtered := coverage[:0]
	for _, item := range coverage {
		if item.JSONFile == "" {
			continue
		}
		if _, ok := exists[item.JSONFile]; ok {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func readSessionCoverage(dir string) ([]LogCoverage, error) {
	path := filepath.Join(dir, sessionLogName)
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()

	type sessionState struct {
		from     time.Time
		to       time.Time
		logFile  string
		jsonFile string
	}

	sessions := make(map[string]*sessionState)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for scanner.Scan() {
		var event logSessionEvent
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			continue
		}
		if event.ID == "" {
			continue
		}

		session := sessions[event.ID]
		if session == nil {
			session = &sessionState{}
			sessions[event.ID] = session
		}

		switch event.Type {
		case "start":
			session.from = firstNonZeroTime(event.StartedAt, event.At)
			session.logFile = event.PrettyFile
			session.jsonFile = event.JSONFile
		case "end":
			if event.EndedAt != nil {
				session.to = *event.EndedAt
			} else {
				session.to = event.At
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	activeDir := normalizeReadDir("")
	now := time.Now().In(time.Local)
	coverage := make([]LogCoverage, 0, len(sessions))
	for _, session := range sessions {
		if session.from.IsZero() {
			continue
		}
		if session.to.IsZero() {
			session.to = inferOpenSessionEnd(dir, session.jsonFile, activeDir, now)
		}
		if session.to.Before(session.from) {
			session.to = session.from
		}
		coverage = append(coverage, LogCoverage{
			From:     session.from,
			To:       session.to,
			LogFile:  session.logFile,
			JSONFile: session.jsonFile,
		})
	}
	return coverage, nil
}

func deriveFileCoverage(file logFileInfo) (LogCoverage, error) {
	f, err := os.Open(file.path)
	if err != nil {
		return LogCoverage{}, err
	}
	defer func() { _ = f.Close() }()

	var first time.Time
	var last time.Time
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	for scanner.Scan() {
		var raw rawLogEntry
		if err := json.Unmarshal(scanner.Bytes(), &raw); err != nil {
			continue
		}
		if raw.Time.IsZero() {
			continue
		}
		if first.IsZero() {
			first = raw.Time
		}
		last = raw.Time
	}
	if err := scanner.Err(); err != nil {
		return LogCoverage{}, err
	}

	if first.IsZero() || last.IsZero() {
		info, err := f.Stat()
		if err != nil {
			return LogCoverage{}, err
		}
		first = info.ModTime()
		last = info.ModTime()
	}

	return LogCoverage{
		From:     first,
		To:       last,
		JSONFile: file.name,
		LogFile:  strings.TrimSuffix(file.name, jsonLogExt) + prettyLogExt,
	}, nil
}

func inferOpenSessionEnd(dir, jsonFile, activeDir string, now time.Time) time.Time {
	if normalizeLogDir(dir) == activeDir {
		return now
	}
	if jsonFile != "" {
		if info, err := os.Stat(filepath.Join(dir, jsonFile)); err == nil {
			return info.ModTime()
		}
	}
	return now
}

func coverageOverlapsFilter(coverage []LogCoverage, filter LogFilter) bool {
	if len(coverage) == 0 {
		return false
	}
	if filter.From.IsZero() && filter.To.IsZero() {
		return true
	}

	for _, item := range coverage {
		if rangesOverlap(item.From, item.To, filter.From, filter.To) {
			return true
		}
	}
	return false
}

func coverageFullyCoversFilter(coverage []LogCoverage, filter LogFilter) (bool, []LogTimeRange) {
	if len(coverage) == 0 {
		return false, requestedUnavailableRanges(filter)
	}
	if filter.From.IsZero() && filter.To.IsZero() {
		return true, nil
	}

	from, to, ok := requestedCoverageBounds(coverage, filter)
	if !ok {
		return false, requestedUnavailableRanges(filter)
	}

	cursor := from
	var gaps []LogTimeRange
	for _, item := range coverage {
		if item.To.Before(cursor) {
			continue
		}
		if item.From.After(cursor) {
			gaps = append(gaps, LogTimeRange{From: cursor, To: minTime(item.From, to)})
		}
		if item.To.After(cursor) {
			cursor = item.To
		}
		if !cursor.Before(to) {
			break
		}
	}
	if cursor.Before(to) {
		gaps = append(gaps, LogTimeRange{From: cursor, To: to})
	}
	return len(gaps) == 0, gaps
}

func requestedCoverageBounds(coverage []LogCoverage, filter LogFilter) (time.Time, time.Time, bool) {
	first := coverage[0].From
	last := coverage[0].To
	for _, item := range coverage[1:] {
		if item.From.Before(first) {
			first = item.From
		}
		if item.To.After(last) {
			last = item.To
		}
	}

	from := filter.From
	to := filter.To
	if from.IsZero() {
		from = first
	}
	if to.IsZero() {
		to = last
	}
	if to.Before(from) {
		return time.Time{}, time.Time{}, false
	}
	return from, to, true
}

func requestedUnavailableRanges(filter LogFilter) []LogTimeRange {
	if filter.From.IsZero() && filter.To.IsZero() {
		return nil
	}
	from := filter.From
	to := filter.To
	if from.IsZero() || to.IsZero() || to.Before(from) {
		return nil
	}
	return []LogTimeRange{{From: from, To: to}}
}

func rangesOverlap(aFrom, aTo, bFrom, bTo time.Time) bool {
	if bFrom.IsZero() && bTo.IsZero() {
		return true
	}
	if bFrom.IsZero() {
		return !aFrom.After(bTo)
	}
	if bTo.IsZero() {
		return !aTo.Before(bFrom)
	}
	return !aTo.Before(bFrom) && !aFrom.After(bTo)
}

func mergeCoverage(items []LogCoverage) []LogCoverage {
	sort.Slice(items, func(i, j int) bool {
		return items[i].From.Before(items[j].From)
	})
	return items
}

func firstNonZeroTime(values ...time.Time) time.Time {
	for _, value := range values {
		if !value.IsZero() {
			return value
		}
	}
	return time.Time{}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
