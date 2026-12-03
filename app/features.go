package app

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/protobuf-orm/protoc-gen-orm-service/internal/ast"
	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

// contractEdition is the edition every contract is written in.
var contractEdition = descriptorpb.Edition_EDITION_2023

// fieldPresence is the one feature a contract does not take from its schema
// file. A schema says IMPLICIT for its rows, and a request has to tell a field
// left out from one set to its zero, so a contract keeps protobuf's default
// and says IMPLICIT field by field where it means it (see
// [fileWork.xMsgAddRequest]).
const fieldPresence protoreflect.Name = "field_presence"

// fileFeatures answers the file-level features the contract written beside
// the schema file `src` says: every one the schema file says, but
// [fieldPresence], read off its options as they are rather than from a list
// of names, so a feature protobuf comes to have is carried the day a schema
// sets it. A feature of an extension (`features.(pb.go).api_level`) is
// carried with the import that declares it.
//
// What cannot be carried is refused, naming the file and the feature: one the
// plugin cannot read (an extension it does not know), and one the contract's
// edition does not have.
func fileFeatures(src *protogen.File) (opts []ast.Option, imports []string, err error) {
	path := src.Desc.Path()
	fo, _ := src.Desc.Options().(*descriptorpb.FileOptions)
	fs := fo.GetFeatures()
	if fs == nil {
		return nil, nil, nil
	}

	errs := []error{}
	var walk func(m protoreflect.Message, prefix string, top bool)
	walk = func(m protoreflect.Message, prefix string, top bool) {
		if len(m.GetUnknown()) > 0 {
			errs = append(errs, fmt.Errorf("%s: a feature under option %s is one this plugin cannot read, so the contract cannot say it: build the plugin with the extension that declares it, or leave the feature out", path, prefix))
		}

		type set struct {
			fd protoreflect.FieldDescriptor
			v  protoreflect.Value
		}
		vs := []set{}
		m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
			vs = append(vs, set{fd, v})
			return true
		})
		slices.SortFunc(vs, func(a, b set) int { return cmp.Compare(a.fd.Number(), b.fd.Number()) })

		for _, s := range vs {
			fd, v := s.fd, s.v
			if top && !fd.IsExtension() && fd.Name() == fieldPresence {
				continue
			}

			name := prefix + "." + string(fd.Name())
			if fd.IsExtension() {
				name = prefix + ".(" + string(fd.FullName()) + ")"
				imports = append(imports, fd.ParentFile().Path())
			}
			if err := supported(fd, v); err != nil {
				errs = append(errs, fmt.Errorf("%s: option %s: %w", path, name, err))
				continue
			}

			switch {
			case fd.IsList() || fd.IsMap():
				errs = append(errs, fmt.Errorf("%s: option %s is a list, and this plugin writes no feature of that kind into a contract: leave it out of the schema file", path, name))
			case fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind:
				walk(v.Message(), name, false)
			default:
				c, err := constant(fd, v)
				if err != nil {
					errs = append(errs, fmt.Errorf("%s: option %s: %w", path, name, err))
					continue
				}
				opts = append(opts, ast.Option{Known: true, Name: name, Value: c})
			}
		}
	}
	walk(fs.ProtoReflect(), "features", true)

	if len(errs) > 0 {
		return nil, nil, errors.Join(errs...)
	}
	return opts, imports, nil
}

// supported says why a feature cannot be written in a contract of
// [contractEdition], read from what descriptor.proto says of the feature and
// of its value, or nil.
func supported(fd protoreflect.FieldDescriptor, v protoreflect.Value) error {
	check := func(o proto.Message, what string) error {
		var s *descriptorpb.FieldOptions_FeatureSupport
		switch o := o.(type) {
		case *descriptorpb.FieldOptions:
			s = o.GetFeatureSupport()
		case *descriptorpb.EnumValueOptions:
			s = o.GetFeatureSupport()
		}
		if s == nil {
			return nil
		}
		if s.EditionIntroduced != nil && s.GetEditionIntroduced() > contractEdition {
			return fmt.Errorf("%s is introduced in %s, and a contract is written in %s: leave it out of the schema file", what, s.GetEditionIntroduced(), contractEdition)
		}
		if s.EditionRemoved != nil && s.GetEditionRemoved() <= contractEdition {
			return fmt.Errorf("%s is removed in %s, and a contract is written in %s: leave it out of the schema file", what, s.GetEditionRemoved(), contractEdition)
		}
		return nil
	}

	if err := check(fd.Options(), "the feature"); err != nil {
		return err
	}
	if fd.Kind() == protoreflect.EnumKind {
		if ev := fd.Enum().Values().ByNumber(v.Enum()); ev != nil {
			if err := check(ev.Options(), "the value "+string(ev.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// constant writes a feature's value as the schema would.
func constant(fd protoreflect.FieldDescriptor, v protoreflect.Value) (ast.Constant, error) {
	switch fd.Kind() {
	case protoreflect.EnumKind:
		ev := fd.Enum().Values().ByNumber(v.Enum())
		if ev == nil {
			return nil, fmt.Errorf("the value %d is none of %s's", v.Enum(), fd.Enum().FullName())
		}
		return ast.Value(ev.Name()), nil
	case protoreflect.BoolKind:
		return ast.Bool(v.Bool()), nil
	case protoreflect.StringKind:
		return ast.String(v.String()), nil
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return ast.Value(strconv.FormatInt(v.Int(), 10)), nil
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind,
		protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return ast.Value(strconv.FormatUint(v.Uint(), 10)), nil
	default:
		return nil, fmt.Errorf("it is a %s, and this plugin writes no feature of that kind into a contract: leave it out of the schema file", fd.Kind())
	}
}
