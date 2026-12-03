package app

import (
	"fmt"

	"github.com/protobuf-orm/protobuf-orm/graph"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// ProtoType returns string representation of protobuf type of given field
// and the filepath to the type if the type is Enum or Message.
func ProtoType(f graph.Field) (string, string) {
	return protoType(f.Descriptor())
}

// protoType answers the type a field is written with, and the file a contract
// imports for it: the file that declares the type, for an enum as for a
// message, and for a map's value as for a field. It is not the file of the
// field that names the type, which an enum was taken to be, so an entity keyed
// by, or holding, an enum of another file had a contract that could not find
// it.
func protoType(d protoreflect.FieldDescriptor) (string, string) {
	kind := d.Kind()
	switch kind {
	case protoreflect.EnumKind:
		return declared(d.Enum())
	case protoreflect.MessageKind:
		if d.IsMap() {
			k := d.MapKey().Kind().String()
			v, p := protoType(d.MapValue())
			return fmt.Sprintf("map<%s, %s>", k, v), p
		}
		return declared(d.Message())
	default:
		return kind.String(), ""
	}
}

// declared answers a named type's full name and the path of the file that
// declares it.
func declared(d protoreflect.Descriptor) (string, string) {
	return string(d.FullName()), d.ParentFile().Path()
}
