package gostcore

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-gost/core/logger"
)

const maxRingLogs = 500

// LogEntry represents a single structured log line exposed to Swift.
type LogEntry struct {
	Timestamp string `json:"timestamp"`
	Level     string `json:"level"`
	Message   string `json:"message"`
}

// LogHandler receives log messages emitted by gostcore.
// Exported for gomobile Swift/Objective-C callbacks.
type LogHandler interface {
	OnLog(level string, message string)
}

type logState struct {
	mu      sync.RWMutex
	level   logger.LogLevel
	handler LogHandler
	entries []LogEntry
}

func newLogState(level logger.LogLevel) *logState {
	if level == "" {
		level = logger.InfoLevel
	}
	return &logState{
		level:   level,
		entries: make([]LogEntry, 0, 128),
	}
}

func (s *logState) setHandler(h LogHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handler = h
}

func (s *logState) setLevel(level logger.LogLevel) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if level == "" {
		level = logger.InfoLevel
	}
	s.level = level
}

func (s *logState) getLevel() logger.LogLevel {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.level
}

func (s *logState) emit(level logger.LogLevel, fields map[string]any, msg string) {
	if !levelEnabled(s.getLevel(), level) {
		return
	}

	formatted := formatLogMessage(fields, msg)
	entry := LogEntry{
		Timestamp: time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		Level:     string(level),
		Message:   formatted,
	}

	s.mu.Lock()
	if len(s.entries) >= maxRingLogs {
		// Drop oldest entry in-place to keep memory bounded on iOS.
		copy(s.entries, s.entries[1:])
		s.entries[len(s.entries)-1] = entry
	} else {
		s.entries = append(s.entries, entry)
	}
	h := s.handler
	s.mu.Unlock()

	if h != nil {
		h.OnLog(entry.Level, entry.Message)
	}
}

func (s *logState) recentJSON(limit int) string {
	s.mu.RLock()
	n := len(s.entries)
	if limit <= 0 || limit > n {
		limit = n
	}
	snapshot := make([]LogEntry, limit)
	copy(snapshot, s.entries[n-limit:])
	s.mu.RUnlock()

	data, err := json.Marshal(snapshot)
	if err != nil {
		return "[]"
	}
	return string(data)
}

func (s *logState) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = s.entries[:0]
}

// iosLogger implements github.com/go-gost/core/logger.Logger without calling os.Exit on Fatal.
type iosLogger struct {
	state  *logState
	fields map[string]any
}

func newIOSLogger(state *logState) logger.Logger {
	return &iosLogger{state: state}
}

func (l *iosLogger) WithFields(fields map[string]any) logger.Logger {
	merged := make(map[string]any, len(l.fields)+len(fields))
	for k, v := range l.fields {
		merged[k] = v
	}
	for k, v := range fields {
		merged[k] = v
	}
	return &iosLogger{
		state:  l.state,
		fields: merged,
	}
}

func (l *iosLogger) Trace(args ...any) {
	l.state.emit(logger.TraceLevel, l.fields, fmt.Sprint(args...))
}

func (l *iosLogger) Tracef(format string, args ...any) {
	l.state.emit(logger.TraceLevel, l.fields, fmt.Sprintf(format, args...))
}

func (l *iosLogger) Debug(args ...any) {
	l.state.emit(logger.DebugLevel, l.fields, fmt.Sprint(args...))
}

func (l *iosLogger) Debugf(format string, args ...any) {
	l.state.emit(logger.DebugLevel, l.fields, fmt.Sprintf(format, args...))
}

func (l *iosLogger) Info(args ...any) {
	l.state.emit(logger.InfoLevel, l.fields, fmt.Sprint(args...))
}

func (l *iosLogger) Infof(format string, args ...any) {
	l.state.emit(logger.InfoLevel, l.fields, fmt.Sprintf(format, args...))
}

func (l *iosLogger) Warn(args ...any) {
	l.state.emit(logger.WarnLevel, l.fields, fmt.Sprint(args...))
}

func (l *iosLogger) Warnf(format string, args ...any) {
	l.state.emit(logger.WarnLevel, l.fields, fmt.Sprintf(format, args...))
}

func (l *iosLogger) Error(args ...any) {
	l.state.emit(logger.ErrorLevel, l.fields, fmt.Sprint(args...))
}

func (l *iosLogger) Errorf(format string, args ...any) {
	l.state.emit(logger.ErrorLevel, l.fields, fmt.Sprintf(format, args...))
}

// Fatal logs at fatal level without terminating the iOS app or PacketTunnel extension process.
func (l *iosLogger) Fatal(args ...any) {
	l.state.emit(logger.FatalLevel, l.fields, fmt.Sprint(args...))
}

// Fatalf logs at fatal level without terminating the iOS app or PacketTunnel extension process.
func (l *iosLogger) Fatalf(format string, args ...any) {
	l.state.emit(logger.FatalLevel, l.fields, fmt.Sprintf(format, args...))
}

func (l *iosLogger) GetLevel() logger.LogLevel {
	return l.state.getLevel()
}

func (l *iosLogger) IsLevelEnabled(level logger.LogLevel) bool {
	return levelEnabled(l.state.getLevel(), level)
}

func levelRank(lvl logger.LogLevel) int {
	switch logger.LogLevel(strings.ToLower(string(lvl))) {
	case logger.TraceLevel:
		return 0
	case logger.DebugLevel:
		return 1
	case logger.InfoLevel:
		return 2
	case logger.WarnLevel:
		return 3
	case logger.ErrorLevel:
		return 4
	case logger.FatalLevel:
		return 5
	default:
		return 2
	}
}

func levelEnabled(configured, candidate logger.LogLevel) bool {
	return levelRank(candidate) >= levelRank(configured)
}

func formatLogMessage(fields map[string]any, msg string) string {
	if len(fields) == 0 {
		return msg
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	for _, k := range keys {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%s=%v", k, fields[k])
	}
	if msg != "" {
		b.WriteString(" | ")
		b.WriteString(msg)
	}
	return b.String()
}
