package typesystem

// SliceClass identifies the managed representation selected by the element
// contract. Other element kinds remain unsupported until they have an owner.
func (t Type) SliceClass() string {
	if t.Kind != Slice || t.Element == nil {
		return ""
	}
	switch t.Element.Kind {
	case Int:
		return "JossIntView"
	case U8:
		return "JossByteView"
	}
	return ""
}

func (t Type) AsSlice() Type {
	if t.Kind == Class {
		switch t.Name {
		case "JossIntView":
			return Parse("slice<int>")
		case "JossByteView":
			return Parse("slice<u8>")
		}
	}
	return t
}
