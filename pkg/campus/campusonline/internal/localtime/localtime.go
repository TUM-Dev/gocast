// Package localtime decodes CAMPUSonline's LocalDateTime, a date-time without an offset.
package localtime

import (
	"fmt"
	"strings"
	"time"
)

const layout = "2006-01-02T15:04:05"

// LocalDateTime is a wall-clock time with no zone. In places it in one.
type LocalDateTime struct {
	wall time.Time
}

func (l *LocalDateTime) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		return nil
	}
	// Fractional seconds are optional, so parse with them and fall back without.
	t, err := time.Parse(layout+".999999999", s)
	if err != nil {
		if t, err = time.Parse(layout, s); err != nil {
			return fmt.Errorf("parsing local date-time %q: %w", s, err)
		}
	}
	l.wall = t
	return nil
}

func (l LocalDateTime) MarshalJSON() ([]byte, error) {
	return []byte(`"` + l.wall.Format(layout) + `"`), nil
}

// In reads the wall clock as a time in loc.
func (l LocalDateTime) In(loc *time.Location) time.Time {
	w := l.wall
	return time.Date(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute(), w.Second(), w.Nanosecond(), loc)
}

// IsZero reports whether no time was decoded.
func (l LocalDateTime) IsZero() bool { return l.wall.IsZero() }
