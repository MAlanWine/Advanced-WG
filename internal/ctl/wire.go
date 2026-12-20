package ctl

import (
	"encoding/json"

	"advancedwg/internal/config"
)

// Some option fields are pointers to slices, where a nil pointer means "leave
// unchanged" and a pointer to an empty list means "clear". encoding/json writes
// a nil slice as null, and null decodes back to a nil pointer: a list that was
// emptied (for example a relay chain with every node unticked, which yields a
// nil slice) would turn into "leave unchanged" on the way through IPC. The
// MarshalJSON methods below always write such a list as [] instead.

// emptyList returns p, or a pointer to an empty non-nil slice when p points at
// a nil slice.
func emptyList[T any](p *[]T) *[]T {
	if p != nil && *p == nil {
		e := []T{}
		return &e
	}
	return p
}

// MarshalJSON writes a cleared chain as [] (see emptyList).
func (o ClientOptions) MarshalJSON() ([]byte, error) {
	type plain ClientOptions
	o.Chain = emptyList(o.Chain)
	return json.Marshal(plain(o))
}

// MarshalJSON writes a cleared chain as [] (see emptyList).
func (c NetClient) MarshalJSON() ([]byte, error) {
	type plain NetClient
	c.Chain = emptyList(c.Chain)
	return json.Marshal(plain(c))
}

// MarshalJSON writes an emptied peer list as [] (see emptyList).
func (s NetServer) MarshalJSON() ([]byte, error) {
	type plain NetServer
	s.Peers = emptyList[config.Peer](s.Peers)
	return json.Marshal(plain(s))
}
