package httpapi

import (
	"encoding/base64"
	"errors"
	"strconv"
)

// A cursor marks where the next page starts. To clients it is opaque: they
// pass back what they were given. Encoding it, rather than exposing the raw
// number, keeps clients from depending on what it happens to contain, so the
// way pagination works can change without breaking them.

var errInvalidCursor = errors.New("invalid cursor")

// encodeCursor turns a position into the string given to clients.
func encodeCursor(position int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(position, 10)))
}

// decodeCursor reverses encodeCursor. Anything a client could not have been
// given returns errInvalidCursor.
func decodeCursor(cursor string) (int64, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, errInvalidCursor
	}
	position, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || position < 1 || encodeCursor(position) != cursor {
		return 0, errInvalidCursor
	}
	return position, nil
}
