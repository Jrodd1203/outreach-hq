package httpapi

import (
	"errors"
	"math"
	"testing"
)

func TestCursorRoundTrip(t *testing.T) {
	for _, position := range []int64{1, 2, 42, 1 << 40, math.MaxInt64} {
		cursor := encodeCursor(position)
		got, err := decodeCursor(cursor)
		if err != nil || got != position {
			t.Errorf("decodeCursor(encodeCursor(%d)) = %d, %v", position, got, err)
		}
	}
}

func TestDecodeCursorRejectsWhatTheServerNeverIssued(t *testing.T) {
	for _, bad := range []string{
		"",
		"42", // a raw number, not an encoded one
		"not base64!",
		encodeCursor(0), // positions start at 1
		encodeCursor(-5),
		"MDQy",                         // "042": decodes, but the server would have written "42"
		"NDIg",                         // "42 " with a trailing space
		"OTk5OTk5OTk5OTk5OTk5OTk5OTk5", // a number too large for int64
		encodeCursor(42) + "=",         // padding the server does not use
	} {
		if got, err := decodeCursor(bad); !errors.Is(err, errInvalidCursor) {
			t.Errorf("decodeCursor(%q) = %d, %v; want errInvalidCursor", bad, got, err)
		}
	}
}
