package logbuf

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

// Level 是两种日志共用的级别（sing-box 有 trace，slog 没有），只用于过滤与显示。
type Level int8

const (
	LevelTrace Level = iota
	LevelDebug
	LevelInfo
	LevelWarn
	LevelError // sing-box 的 fatal、panic 也归到这里
)

var levelNames = [...]string{"trace", "debug", "info", "warn", "error"}

// ErrInvalidLevel 表示级别的名字认不出来，或这个场合不允许这个级别。
var ErrInvalidLevel = errors.New("invalid log level")

func (l Level) String() string {
	if l >= LevelTrace && int(l) < len(levelNames) {
		return levelNames[l]
	}
	return fmt.Sprintf("level(%d)", l)
}

// ParseLevel 认 trace/debug/info/warn/error（不区分大小写），与 sing-box 配置里 log.level 的写法一致。
func ParseLevel(s string) (Level, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	for i, name := range levelNames {
		if s == name {
			return Level(i), nil
		}
	}
	return 0, fmt.Errorf("%w %q: want trace, debug, info, warn or error", ErrInvalidLevel, s)
}

// FromSlog 把 slog 的级别归到最近的一档（低于 Debug 的算 trace）。
func FromSlog(l slog.Level) Level {
	switch {
	case l < slog.LevelDebug:
		return LevelTrace
	case l < slog.LevelInfo:
		return LevelDebug
	case l < slog.LevelWarn:
		return LevelInfo
	case l < slog.LevelError:
		return LevelWarn
	}
	return LevelError
}

// Slog 是面板日志的最低级别对应的 slog 级别。面板没有 trace 级的日志，不接受它（选了也不会多出任何一行）。
func (l Level) Slog() (slog.Level, error) {
	switch l {
	case LevelDebug:
		return slog.LevelDebug, nil
	case LevelInfo:
		return slog.LevelInfo, nil
	case LevelWarn:
		return slog.LevelWarn, nil
	case LevelError:
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("%w: the panel log level must be debug, info, warn or error", ErrInvalidLevel)
}
