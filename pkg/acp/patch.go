package acp

import (
	"encoding/json"
	"reflect"
)

// Patch is a field of an update that changes a value the receiver stores. It
// has three states, one per form of the member on the wire:
//
//   - unset (the zero value): the member is absent and the stored value stays;
//   - null: the member is null, which resets the stored value to its default;
//   - set: the member holds a value, which replaces the stored one.
//
// Tag a Patch field omitzero so an unset one is left out.
type Patch[T any] struct {
	value T
	state patchState
}

type patchState uint8

const (
	patchUnset patchState = iota
	patchNull
	patchSet
)

// PatchSet replaces the stored value with v. A nil slice or map is written as
// an empty one so that it does not read as null. A nil json.RawMessage or
// pointer is null.
func PatchSet[T any](v T) Patch[T] { return Patch[T]{value: v, state: patchSet} }

// PatchNull resets the stored value to its default.
func PatchNull[T any]() Patch[T] { return Patch[T]{state: patchNull} }

// PatchFromPtr replaces the stored value with *p, or leaves it for a nil p.
func PatchFromPtr[T any](p *T) Patch[T] {
	if p == nil {
		return Patch[T]{}
	}
	return PatchSet(*p)
}

// Value returns the value of a set Patch and true.
func (p Patch[T]) Value() (T, bool) { return p.value, p.state == patchSet }

// Ptr returns a pointer to a copy of the value of a set Patch, or nil.
func (p Patch[T]) Ptr() *T {
	if p.state != patchSet {
		return nil
	}
	return &p.value
}

func (p Patch[T]) IsNull() bool  { return p.state == patchNull }
func (p Patch[T]) IsUnset() bool { return p.state == patchUnset }

// IsZero lets omitzero leave an unset Patch out.
func (p Patch[T]) IsZero() bool { return p.state == patchUnset }

func (p Patch[T]) MarshalJSON() ([]byte, error) {
	if p.state != patchSet {
		return []byte("null"), nil
	}
	v := reflect.ValueOf(&p.value).Elem()
	if (v.Kind() == reflect.Slice || v.Kind() == reflect.Map) && v.IsNil() && !v.Type().Implements(marshalerType) {
		if v.Kind() == reflect.Slice {
			return []byte("[]"), nil
		}
		return []byte("{}"), nil
	}
	return json.Marshal(p.value)
}

var marshalerType = reflect.TypeFor[json.Marshaler]()

// UnmarshalJSON runs only for a member that is present, so an absent one
// leaves the Patch unset.
func (p *Patch[T]) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*p = PatchNull[T]()
		return nil
	}
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*p = PatchSet(v)
	return nil
}
