package meta

import (
	"maps"
	"slices"
)

// Layer holds field values set over a base, such as one table of
// turnip.toml. A field has three states: missing from the map is absent and
// keeps the base value, present with no values clears the field, and
// present with values sets it.
type Layer map[string][]string

// Lookup returns a field's values and whether the layer holds the field.
func (l Layer) Lookup(name string) ([]string, bool) {
	v, ok := l[name]
	return v, ok
}

// Clear sets a field to no value.
func (l Layer) Clear(name string) { l[name] = []string{} }

// Clone returns a deep copy.
func (l Layer) Clone() Layer {
	if l == nil {
		return nil
	}
	out := make(Layer, len(l))
	for k, v := range l {
		out[k] = slices.Clone(v)
		if out[k] == nil {
			out[k] = []string{}
		}
	}
	return out
}

// Names returns the fields the layer holds, in registry order, then any
// others sorted.
func (l Layer) Names() []string {
	var out []string
	for _, f := range registry {
		if _, ok := l[f.Name]; ok {
			out = append(out, f.Name)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(l)) {
		if _, ok := byName[k]; !ok {
			out = append(out, k)
		}
	}
	return out
}

// Resolve returns a track's effective values: each field from the first
// layer that holds it, else from base. Cleared fields are left out, as
// empty values are everywhere in Values.
func Resolve(base Values, layers ...Layer) Values {
	out := Values{}
	for k, v := range base {
		out.Set(k, v...)
	}
	for i := len(layers) - 1; i >= 0; i-- {
		for k, v := range layers[i] {
			out.Set(k, v...)
		}
	}
	return out
}
