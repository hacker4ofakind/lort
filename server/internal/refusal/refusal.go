// Package refusal marks the errors whose text was written for the person who triggered them
// ("pick a board", "that card is already in Planned"). The API shows those as they are. Any other
// error is a failure nobody wrote words for (a database or disk problem), so the API answers it
// with a generic message and keeps the details in the log.
package refusal

import (
	"errors"
	"fmt"
)

// Error is a refusal. Compare sentinels with errors.Is: each New call makes a distinct value.
type Error struct{ msg string }

func (e *Error) Error() string { return e.msg }

// New returns a refusal with the given sentence.
func New(msg string) error { return &Error{msg} }

// Newf is New with fmt.Sprintf formatting.
func Newf(format string, args ...any) error { return &Error{fmt.Sprintf(format, args...)} }

// Is reports whether err is, or wraps, a refusal.
func Is(err error) bool {
	var r *Error
	return errors.As(err, &r)
}
