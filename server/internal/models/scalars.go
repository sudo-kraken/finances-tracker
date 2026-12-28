package models

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// errUnsupported is returned when a scan value type is not handled.
var errUnsupported = errors.New("models: unsupported scan type")

// NullBool, NullString, NullInt64 and NullTime are thin helpers so row
// structs stay driver-agnostic (SQLite returns ints/floats/strings, PG
// returns strings for NUMERIC).

type NullBool struct {
	Bool  bool
	Valid bool
}

func (n *NullBool) Scan(value any) error {
	var b sql.NullBool
	if err := b.Scan(value); err != nil {
		return err
	}
	n.Bool, n.Valid = b.Bool, b.Valid
	return nil
}

type NullString struct {
	String string
	Valid  bool
}

func (n *NullString) Scan(value any) error {
	var s sql.NullString
	if err := s.Scan(value); err != nil {
		return err
	}
	n.String, n.Valid = s.String, s.Valid
	return nil
}

type NullInt64 struct {
	Int64 int64
	Valid bool
}

func (n *NullInt64) Scan(value any) error {
	var i sql.NullInt64
	if err := i.Scan(value); err != nil {
		return err
	}
	n.Int64, n.Valid = i.Int64, i.Valid
	return nil
}

// NullTime parses naive UTC timestamps ("YYYY-MM-DD HH:MM:SS[.ffffff]",
// "YYYY-MM-DDTHH:MM:SS[+00:00]") as written by the Python app.
type NullTime struct {
	Time  time.Time
	Valid bool
}

var timeLayouts = []string{
	"2006-01-02 15:04:05.999999-07:00",
	"2006-01-02 15:04:05.999999-0700",
	"2006-01-02 15:04:05.999999",
	"2006-01-02T15:04:05.999999Z07:00",
	"2006-01-02T15:04:05.999999",
	"2006-01-02 15:04:05",
	"2006-01-02T15:04:05",
	"2006-01-02",
}

func (n *NullTime) Scan(value any) error {
	if value == nil {
		n.Time, n.Valid = time.Time{}, false
		return nil
	}
	var s string
	switch v := value.(type) {
	case []byte:
		s = string(v)
	case string:
		s = v
	case time.Time:
		n.Time, n.Valid = v.UTC(), true
		return nil
	default:
		return errUnsupported
	}
	parsed, ok := ParseNaiveUTC(s)
	if !ok {
		return errUnsupported
	}
	n.Time, n.Valid = parsed, true
	return nil
}

// ParseNaiveUTC parses timestamps as stored by the Python app. Values with an
// explicit offset are converted to UTC; naive values are taken as UTC.
func ParseNaiveUTC(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	for _, layout := range timeLayouts {
		if t, err := time.Parse(layout, value); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// NaiveUTCNow returns the current time truncated to microseconds, mirroring
// datetime.now(timezone.utc).replace(tzinfo=None).
func NaiveUTCNow() time.Time {
	now := time.Now().UTC()
	return time.Date(
		now.Year(), now.Month(), now.Day(),
		now.Hour(), now.Minute(), now.Second(), now.Nanosecond()/1000*1000,
		time.UTC,
	)
}

// FormatNaive renders a naive UTC timestamp the way Python's str(datetime)
// does ("2006-01-02 15:04:05[.ffffff]", microseconds omitted when zero).
func FormatNaive(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	t = t.UTC()
	if t.Nanosecond() == 0 {
		return t.Format("2006-01-02 15:04:05")
	}
	return t.Format("2006-01-02 15:04:05.000000")
}

// FormatISO renders a naive UTC timestamp like Python datetime.isoformat()
// for JSON payloads ("2006-01-02T15:04:05[.ffffff]").
func FormatISO(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	t = t.UTC()
	if t.Nanosecond() == 0 {
		return t.Format("2006-01-02T15:04:05")
	}
	return t.Format("2006-01-02T15:04:05.000000")
}

// NaiveUTC is the storage string for a naive UTC timestamp with fixed-width
// microseconds so lexicographic ORDER BY matches chronological order.
func NaiveUTC(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02 15:04:05.000000")
}
