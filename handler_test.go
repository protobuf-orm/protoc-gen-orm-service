package main

import (
	"testing"

	"github.com/protobuf-orm/protobuf-orm/ormpb"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"
)

// What a schema cannot be written as is refused by the plugin's error, and a
// plugin that answers an error writes nothing: not the file that is wrong, and
// not the others of the run either. A contract written wrong is an input of
// the next run, which then fails before any plugin runs.
//
// The schemas are built here rather than kept under proto/, since `buf
// generate` runs this plugin over everything there and would be refused.

func field(name string, number int32, t descriptorpb.FieldDescriptorProto_Type, opts *ormpb.FieldOptions) *descriptorpb.FieldDescriptorProto {
	o := &descriptorpb.FieldOptions{}
	proto.SetExtension(o, ormpb.E_Field, opts)
	return &descriptorpb.FieldDescriptorProto{
		Name:     proto.String(name),
		Number:   proto.Int32(number),
		Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
		Type:     t.Enum(),
		JsonName: proto.String(name),
		Options:  o,
	}
}

func key(name string, number int32) *descriptorpb.FieldDescriptorProto {
	return field(name, number, descriptorpb.FieldDescriptorProto_TYPE_STRING, ormpb.FieldOptions_builder{Key: proto.Bool(true)}.Build())
}

func plain(name string, number int32) *descriptorpb.FieldDescriptorProto {
	return field(name, number, descriptorpb.FieldDescriptorProto_TYPE_STRING, &ormpb.FieldOptions{})
}

func index(name string, unique bool, refs ...*descriptorpb.FieldDescriptorProto) *ormpb.Index {
	rs := []*ormpb.Ref{}
	for _, f := range refs {
		rs = append(rs, ormpb.Ref_builder{Name: f.GetName(), Number: f.GetNumber()}.Build())
	}
	return ormpb.Index_builder{Name: proto.String(name), Unique: proto.Bool(unique), Refs: rs}.Build()
}

func entity(name string, get bool, fields []*descriptorpb.FieldDescriptorProto, indexes ...*ormpb.Index) *descriptorpb.DescriptorProto {
	rpc := ormpb.RpcOptions_builder{}
	if get {
		rpc.Get = &ormpb.RpcGet{}
	}
	o := &descriptorpb.MessageOptions{}
	proto.SetExtension(o, ormpb.E_Message, ormpb.MessageOptions_builder{
		Rpc:     rpc.Build(),
		Indexes: indexes,
	}.Build())
	return &descriptorpb.DescriptorProto{
		Name:    proto.String(name),
		Field:   fields,
		Options: o,
	}
}

func file(path string, msgs ...*descriptorpb.DescriptorProto) *descriptorpb.FileDescriptorProto {
	return &descriptorpb.FileDescriptorProto{
		Name:       proto.String(path),
		Package:    proto.String("t"),
		Dependency: []string{"orm.proto"},
		Syntax:     proto.String("editions"),
		Edition:    descriptorpb.Edition_EDITION_2023.Enum(),
		Options: &descriptorpb.FileOptions{
			GoPackage: proto.String("example.com/t"),
		},
		MessageType: msgs,
	}
}

// run hands the files to the plugin as protoc would and answers its response.
func run(t *testing.T, files ...*descriptorpb.FileDescriptorProto) *pluginpb.CodeGeneratorResponse {
	t.Helper()
	x := require.New(t)

	seen := map[string]bool{}
	fds := []*descriptorpb.FileDescriptorProto{}
	var collect func(fd protoreflect.FileDescriptor)
	collect = func(fd protoreflect.FileDescriptor) {
		if seen[fd.Path()] {
			return
		}
		seen[fd.Path()] = true
		for i := range fd.Imports().Len() {
			collect(fd.Imports().Get(i).FileDescriptor)
		}
		fds = append(fds, protodesc.ToFileDescriptorProto(fd))
	}
	collect(ormpb.File_orm_proto)

	paths := []string{}
	for _, f := range files {
		fds = append(fds, f)
		paths = append(paths, f.GetName())
	}

	p, err := protogen.Options{}.New(&pluginpb.CodeGeneratorRequest{
		FileToGenerate: paths,
		ProtoFile:      fds,
	})
	x.NoError(err)

	h := Handler{}
	if err := h.Run(p); err != nil {
		p.Error(err)
	}
	return p.Response()
}

// refuses runs the plugin over a schema it must refuse, beside one it would
// write, and answers the error.
func refuses(t *testing.T, f *descriptorpb.FileDescriptorProto) string {
	t.Helper()
	x := require.New(t)

	ok := file("t/ok.proto", entity("Fine", true, []*descriptorpb.FieldDescriptorProto{key("id", 1)}))
	x.Empty(run(t, ok).GetError(), "the file beside it is one the plugin writes")
	x.NotEmpty(run(t, ok).GetFile())

	res := run(t, ok, f)
	x.NotEmpty(res.GetError())
	x.Empty(res.GetFile(), "nothing is written")
	return res.GetError()
}

func TestRefusedBeforeWriting(t *testing.T) {
	product, ordinal, serial := plain("product", 2), plain("ordinal", 3), plain("serial", 4)

	t.Run("two members of one number, from the graph", func(t *testing.T) {
		err := refuses(t, file("t/lot.proto", entity("Lot", true,
			[]*descriptorpb.FieldDescriptorProto{key("id", 1), product, ordinal, serial},
			index("by_ordinal", true, product, ordinal),
			index("by_serial", true, product, serial),
		)))
		require.Contains(t, err, "parse entities: t/lot.proto: t.Lot: the reference would have")
		require.Contains(t, err, `2 members of number 2, index "by_ordinal" and index "by_serial"`)
	})

	t.Run("an index named as the reference's oneof", func(t *testing.T) {
		err := refuses(t, file("t/lot.proto", entity("Lot", true,
			[]*descriptorpb.FieldDescriptorProto{key("id", 1), product, ordinal},
			index("key", true, product, ordinal),
		)))
		require.Contains(t, err, `t.Lot: index "key" is named as the oneof of LotRef already is: name the index otherwise`)
	})

	t.Run("an index named as another member of the reference", func(t *testing.T) {
		code := field("code", 5, descriptorpb.FieldDescriptorProto_TYPE_STRING, ormpb.FieldOptions_builder{Unique: proto.Bool(true)}.Build())
		err := refuses(t, file("t/lot.proto", entity("Lot", true,
			[]*descriptorpb.FieldDescriptorProto{key("id", 1), product, ordinal, code},
			index("code", true, product, ordinal),
		)))
		require.Contains(t, err, `t.Lot: index "code" is named as a member of LotRef already is: name the index otherwise`)
		require.NotContains(t, err, `field "code"`, "the index is the one named for it")
	})

	t.Run("a unique field named as the reference's oneof", func(t *testing.T) {
		k := field("key", 5, descriptorpb.FieldDescriptorProto_TYPE_STRING, ormpb.FieldOptions_builder{Unique: proto.Bool(true)}.Build())
		err := refuses(t, file("t/lot.proto", entity("Lot", true,
			[]*descriptorpb.FieldDescriptorProto{key("id", 1), k},
		)))
		require.Contains(t, err, `t.Lot: field "key" is named as the oneof of LotRef already is: name the field otherwise`)
	})

	t.Run("the key named as the reference's oneof", func(t *testing.T) {
		err := refuses(t, file("t/lot.proto", entity("Lot", true,
			[]*descriptorpb.FieldDescriptorProto{key("key", 1)},
		)))
		require.Contains(t, err, `t.Lot: field "key" is named as the oneof of LotRef already is: name the field otherwise`)
	})

	t.Run("a field named key that is not unique is no member, and meets nothing", func(t *testing.T) {
		res := run(t, file("t/lot.proto", entity("Lot", true,
			[]*descriptorpb.FieldDescriptorProto{key("id", 1), plain("key", 2)},
		)))
		require.Empty(t, res.GetError())
		require.Len(t, res.GetFile(), 1)
	})

	t.Run("a unique edge", func(t *testing.T) {
		o := &descriptorpb.FieldOptions{}
		proto.SetExtension(o, ormpb.E_Edge, ormpb.EdgeOptions_builder{Unique: proto.Bool(true)}.Build())
		err := refuses(t, file("t/lot.proto",
			entity("Lot", true, []*descriptorpb.FieldDescriptorProto{
				key("id", 1),
				{
					Name:     proto.String("site"),
					Number:   proto.Int32(2),
					Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
					Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
					TypeName: proto.String(".t.Site"),
					JsonName: proto.String("site"),
					Options:  o,
				},
			}),
			entity("Site", false, []*descriptorpb.FieldDescriptorProto{key("id", 1)}),
		))
		require.Contains(t, err, "t.Lot.site: the edge is unique, and this generator does not write an edge as a way to name a row in LotRef")
	})
}

// A reference is refused only where one is written: an entity whose
// reference nothing asks for is written as it was.
func TestRefNotAskedFor(t *testing.T) {
	x := require.New(t)
	product, ordinal := plain("product", 2), plain("ordinal", 3)

	res := run(t, file("t/lot.proto", entity("Lot", false,
		[]*descriptorpb.FieldDescriptorProto{key("id", 1), product, ordinal},
		index("key", true, product, ordinal),
	)))
	x.Empty(res.GetError())
	x.Len(res.GetFile(), 1)
	x.NotContains(res.GetFile()[0].GetContent(), "LotRef")
}
