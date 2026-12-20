package ctl

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"go.yaml.in/yaml/v3"
)

// Option structs use pointer fields: nil = "leave unchanged", a pointer to a
// zero value = "set to zero / empty / false / clear". Every such field must
// keep that distinction through the encodings it travels in (JSON over IPC,
// YAML for apply/export). A field that turns "set to empty" into "unchanged"
// is the kind of bug that made a relay chain impossible to clear.
//
// This test sets each pointer field, one at a time, to a pointer to its zero
// value (for slices: both a nil and an empty slice) and checks that it comes
// back non-nil and zero. It walks nested option structs too.
func TestOptionZeroValuesSurviveEncoding(t *testing.T) {
	types := []any{
		ServerOptions{}, ClientOptions{}, SettingsOptions{}, ApplyOptions{}, UpgradeRequest{},
		Network{}, NetSettings{}, NetServer{}, NetServerXray{}, NetClient{}, NetNode{},
		NetInbound{}, NetInboundSpec{}, NetInboundCopy{},
	}
	type codec struct {
		name      string
		marshal   func(any) ([]byte, error)
		unmarshal func([]byte, any) error
	}
	codecs := []codec{
		{"json", json.Marshal, json.Unmarshal},
		{"yaml", yaml.Marshal, yaml.Unmarshal},
	}
	for _, v := range types {
		rt := reflect.TypeOf(v)
		for _, c := range codecs {
			if c.name == "yaml" && !hasTag(rt, "yaml") {
				continue // not a YAML type
			}
			checkStruct(t, c.name, rt, c.marshal, c.unmarshal)
		}
	}
}

func hasTag(rt reflect.Type, tag string) bool {
	for i := 0; i < rt.NumField(); i++ {
		if _, ok := rt.Field(i).Tag.Lookup(tag); ok {
			return true
		}
	}
	return false
}

// zeroCases returns the "set to zero" values to try for a pointer field type.
func zeroCases(ft reflect.Type) []reflect.Value {
	elem := ft.Elem()
	var out []reflect.Value
	if elem.Kind() == reflect.Slice {
		nilSlice := reflect.New(elem) // *[]T -> nil slice
		out = append(out, nilSlice)
		empty := reflect.New(elem)
		empty.Elem().Set(reflect.MakeSlice(elem, 0, 0))
		out = append(out, empty)
		return out
	}
	if elem.Kind() == reflect.Map {
		m := reflect.New(elem)
		m.Elem().Set(reflect.MakeMap(elem))
		return []reflect.Value{m}
	}
	return []reflect.Value{reflect.New(elem)} // pointer to the zero value
}

func checkStruct(t *testing.T, codec string, rt reflect.Type, marshal func(any) ([]byte, error), unmarshal func([]byte, any) error) {
	t.Helper()
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		if !f.IsExported() || f.Type.Kind() != reflect.Pointer {
			continue
		}
		if tag := f.Tag.Get(codec); tag == "-" {
			continue
		}
		for _, zero := range zeroCases(f.Type) {
			in := reflect.New(rt)
			in.Elem().Field(i).Set(zero)
			b, err := marshal(in.Interface())
			if err != nil {
				t.Fatalf("%s %s.%s: marshal: %v", codec, rt.Name(), f.Name, err)
			}
			out := reflect.New(rt)
			if err := unmarshal(b, out.Interface()); err != nil {
				t.Fatalf("%s %s.%s: unmarshal %s: %v", codec, rt.Name(), f.Name, b, err)
			}
			got := out.Elem().Field(i)
			desc := fmt.Sprintf("%s %s.%s (encoded as %s)", codec, rt.Name(), f.Name, b)
			if got.IsNil() {
				t.Errorf("%s: a zero/empty value came back as \"not given\"", desc)
				continue
			}
			if e := got.Elem(); (e.Kind() == reflect.Slice || e.Kind() == reflect.Map) && e.Len() != 0 {
				t.Errorf("%s: came back non-empty", desc)
			} else if e.Kind() != reflect.Slice && e.Kind() != reflect.Map && !e.IsZero() {
				t.Errorf("%s: came back non-zero: %v", desc, e.Interface())
			}
		}
	}
}
