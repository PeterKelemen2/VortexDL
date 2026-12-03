package store

import (
	"database/sql/driver"
	"fmt"
	"time"
)

// timeLayout is how SQLAlchemy stored DATETIME values in SQLite: naive UTC
// with microseconds. The Go backend writes the same format, so old and new
// rows compare correctly as text (for example `expires_at > ?`).
const timeLayout = "2006-01-02 15:04:05.000000"

// Formats accepted when reading. When parsing, Go accepts fractional seconds
// after the seconds field even if the layout doesn't mention them.
var parseLayouts = []string{
	"2006-01-02 15:04:05",
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05Z07:00",
	time.RFC3339Nano,
}

// Time is a UTC timestamp stored in the legacy SQLAlchemy text format.
// Use sql.Null[Time] for nullable columns.
type Time struct{ time.Time }

// NewTime returns t in UTC, truncated to the microsecond precision stored in
// the database, so a value read back equals the value written.
func NewTime(t time.Time) Time {
	return Time{t.UTC().Truncate(time.Microsecond)}
}

// Value implements driver.Valuer.
func (t Time) Value() (driver.Value, error) {
	return t.UTC().Format(timeLayout), nil
}

// Scan implements sql.Scanner. The driver may hand over a time.Time (for
// columns declared DATETIME) or the raw text.
func (t *Time) Scan(src any) error {
	switch v := src.(type) {
	case time.Time:
		t.Time = v.UTC()
		return nil
	case string:
		return t.parse(v)
	case []byte:
		return t.parse(string(v))
	case nil:
		return fmt.Errorf("store: NULL timestamp (use sql.Null[store.Time] for nullable columns)")
	default:
		return fmt.Errorf("store: cannot scan %T into a timestamp", src)
	}
}

func (t *Time) parse(s string) error {
	for _, layout := range parseLayouts {
		if p, err := time.Parse(layout, s); err == nil {
			t.Time = p.UTC()
			return nil
		}
	}
	return fmt.Errorf("store: unrecognised timestamp %q", s)
}
