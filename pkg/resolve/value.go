package resolve

import (
	"encoding/json"
	"fmt"
	"strconv"
)

// String returns "unset", "set" or "cleared".
func (s State) String() string {
	switch s {
	case Unset:
		return "unset"
	case Set:
		return "set"
	case Cleared:
		return "cleared"
	}
	return "state(" + strconv.Itoa(int(s)) + ")"
}

// MarshalText implements encoding.TextMarshaler, so JSON shows the name.
func (s State) MarshalText() ([]byte, error) {
	switch s {
	case Unset, Set, Cleared:
		return []byte(s.String()), nil
	}
	return nil, fmt.Errorf("resolve: invalid state %d", int(s))
}

// Location returns "file", "file:line" or "file:line:col" for as much as the
// source knows, and "" when it has no file.
func (s Source) Location() string {
	switch {
	case s.File == "":
		return ""
	case s.Line == 0:
		return s.File
	case s.Column == 0:
		return fmt.Sprintf("%s:%d", s.File, s.Line)
	}
	return fmt.Sprintf("%s:%d:%d", s.File, s.Line, s.Column)
}

// String returns "file:line:col (level)", with ", model shorthand" inside the
// parentheses for shorthand values, and "" for the zero Source.
func (s Source) String() string {
	if s == (Source{}) {
		return ""
	}
	in := string(s.Level)
	if s.Shorthand {
		in += ", model shorthand"
	}
	loc := s.Location()
	if loc == "" {
		return "(" + in + ")"
	}
	return loc + " (" + in + ")"
}

// Get returns the value and true when State is Set.
func (v Value[T]) Get() (T, bool) {
	if v.State != Set {
		var zero T
		return zero, false
	}
	return v.Value, true
}

// MarshalJSON writes {"state":..., "value":..., "source":...}: value only when
// Set (so "" and {} still appear), source unless Unset. It has a value
// receiver so both Value[T] and *Value[T] marshal through it.
func (v Value[T]) MarshalJSON() ([]byte, error) {
	type out struct {
		State  State   `json:"state"`
		Value  *T      `json:"value,omitempty"`
		Source *Source `json:"source,omitempty"`
	}
	o := out{State: v.State}
	if v.State == Set {
		o.Value = &v.Value
	}
	if v.State != Unset {
		o.Source = &v.Source
	}
	return json.Marshal(o)
}
