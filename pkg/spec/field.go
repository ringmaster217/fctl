package spec

import "github.com/ringmaster217/fctl/pkg/diag"

// FieldState says whether a key was absent, null or set in its file.
type FieldState uint8

const (
	// FieldAbsent means the key was not written. It is the zero value, so a
	// zero Field is absent.
	FieldAbsent FieldState = iota
	// FieldNull means the key was written with an explicit null: null, ~, or
	// nothing after the colon.
	FieldNull
	// FieldSet means the key holds a non-null value. The value may still be
	// empty: "", [] and {} are set, not absent.
	FieldSet
)

// String returns "absent", "null" or "set".
func (s FieldState) String() string {
	switch s {
	case FieldAbsent:
		return "absent"
	case FieldNull:
		return "null"
	case FieldSet:
		return "set"
	}
	return "unknown"
}

// Field is one key of a spec object. It keeps apart a key that was not
// written, one written as null, and one with a value, because SPEC §4 gives
// each a different meaning, and it records where the key and value were
// written so later steps can report positions and provenance.
type Field[T any] struct {
	state  FieldState
	value  T
	pos    diag.Pos
	keyPos diag.Pos
}

// FieldOf returns a set field.
func FieldOf[T any](v T, keyPos, pos diag.Pos) Field[T] {
	return Field[T]{state: FieldSet, value: v, pos: pos, keyPos: keyPos}
}

// NullField returns a field written as null.
func NullField[T any](keyPos, pos diag.Pos) Field[T] {
	return Field[T]{state: FieldNull, pos: pos, keyPos: keyPos}
}

// AbsentField returns an absent field (the same as Field[T]{}).
func AbsentField[T any]() Field[T] { return Field[T]{} }

// State returns whether f is absent, null or set.
func (f Field[T]) State() FieldState { return f.state }

// IsAbsent reports whether the key was not written.
func (f Field[T]) IsAbsent() bool { return f.state == FieldAbsent }

// IsNull reports whether the key was written as null.
func (f Field[T]) IsNull() bool { return f.state == FieldNull }

// IsSet reports whether the key holds a non-null value.
func (f Field[T]) IsSet() bool { return f.state == FieldSet }

// IsZero reports whether f is absent.
func (f Field[T]) IsZero() bool { return f.state == FieldAbsent }

// Get returns the value and true when f is set; otherwise the zero T and false.
func (f Field[T]) Get() (T, bool) {
	if f.state != FieldSet {
		var zero T
		return zero, false
	}
	return f.value, true
}

// Value returns the value when f is set and the zero T otherwise.
func (f Field[T]) Value() T {
	v, _ := f.Get()
	return v
}

// Or returns the value when f is set and def otherwise (absent or null).
func (f Field[T]) Or(def T) T {
	if v, ok := f.Get(); ok {
		return v
	}
	return def
}

// Pos is where the value was written (for null, where the null was). It is
// the zero Pos when f is absent; report against the enclosing object instead.
// Pos.Pointer is the JSON pointer of the value inside its file.
func (f Field[T]) Pos() diag.Pos { return f.pos }

// KeyPos is where the key was written. For list items, and for the parts of a
// union written as a single scalar, it equals Pos.
func (f Field[T]) KeyPos() diag.Pos { return f.keyPos }

// AnyValue returns the value as an any when f is set and nil otherwise.
func (f Field[T]) AnyValue() any {
	if f.state != FieldSet {
		return nil
	}
	return f.value
}

// AnyField is implemented by every Field[T]. It lets code that walks the
// types (test encoders, --explain output) read a field without knowing T.
type AnyField interface {
	State() FieldState
	AnyValue() any
	Pos() diag.Pos
	KeyPos() diag.Pos
}

var _ AnyField = Field[string]{}
