package typesystem

import "strings"

// Substitute returns an instantiated type without modifying the declaration.
// A binding replaces a complete type parameter, never part of another name.
func (t Type) Substitute(bindings map[string]Type) Type {
	if len(bindings) == 0 {
		return t
	}
	switch t.Kind {
	case Class:
		if concrete, ok := bindings[t.Name]; ok {
			return concrete
		}
		args := genericArgsOf(t.Name)
		if len(args) > 0 {
			for i, arg := range args {
				args[i] = Parse(arg).Substitute(bindings).String()
			}
			t.Name = baseClassName(t.Name) + "<" + strings.Join(args, ", ") + ">"
		}
	case Union:
		parts := splitUnion(t.Name)
		for i, part := range parts {
			parts[i] = Parse(part).Substitute(bindings).String()
		}
		return Parse(strings.Join(parts, "|"))
	}
	if t.Element != nil {
		v := t.Element.Substitute(bindings)
		t.Element = &v
	}
	if t.Key != nil {
		v := t.Key.Substitute(bindings)
		t.Key = &v
	}
	return t
}
