package app

import (
	"fmt"
	"runtime/debug"
)

// PanicError is a panic that was turned into an error. Its text leaves out the
// stack, whose addresses differ each time.
type PanicError struct {
	Value any
	Stack string
}

func (p *PanicError) Error() string { return fmt.Sprintf("panic: %v", p.Value) }

// Safely calls f and returns its error, or a *PanicError if it panics.
func Safely(f func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = &PanicError{v, string(debug.Stack())}
		}
	}()
	return f()
}
