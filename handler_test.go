package main

import (
	"strings"
	"testing"

	"github.com/protobuf-orm/protobuf-orm/ormpb"
	"github.com/protobuf-orm/protoc-gen-orm-service/app"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/gofeaturespb"
	"google.golang.org/protobuf/types/known/timestamppb"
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
	collect(gofeaturespb.File_google_protobuf_go_features_proto)
	collect(timestamppb.File_google_protobuf_timestamp_proto)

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

	for _, name := range []string{"byX", "ByX"} {
		t.Run("two indexes of one message, by_x and "+name, func(t *testing.T) {
			err := refuses(t, file("t/lot.proto", entity("Lot", true,
				[]*descriptorpb.FieldDescriptorProto{key("id", 1), product, ordinal, serial},
				index("by_x", true, product, serial),
				index(name, true, ordinal, serial),
			)))
			require.Contains(t, err, `t.Lot: index "by_x" and index "`+name+`" are both referenced by the generated LotRefByByX, and are not over the same fields: name one of them otherwise`)
		})
	}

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

// Two indexes whose names make one message are written as they were where the
// message is right for both, or is written for one of them alone.
func TestIndexesOfOneMessage(t *testing.T) {
	product, ordinal := plain("product", 2), plain("ordinal", 3)
	hidden := index("ByX", true, ordinal, product)
	hidden.SetHidden(true)

	for _, tc := range []struct {
		name   string
		second *ormpb.Index
	}{
		{"over the same fields", index("ByX", true, ordinal, product)},
		{"one of them hidden", hidden},
		{"one of them not unique", index("ByX", false, ordinal)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := run(t, file("t/lot.proto", entity("Lot", true,
				[]*descriptorpb.FieldDescriptorProto{key("id", 1), product, ordinal},
				index("by_x", true, product, ordinal), tc.second,
			)))
			require.Empty(t, res.GetError())
			require.Len(t, res.GetFile(), 1)
			require.Equal(t, 1, strings.Count(res.GetFile()[0].GetContent(), "message LotRefByByX {"))
		})
	}
}

// withFeatures is the file `f` saying the features `fs` at its top.
func withFeatures(f *descriptorpb.FileDescriptorProto, fs *descriptorpb.FeatureSet) *descriptorpb.FileDescriptorProto {
	f.GetOptions().Features = fs
	return f
}

// A contract says every file-level feature its schema file says, but
// presence; a schema file that says none, or presence alone, gets the
// contract it did.
func TestContractTakesFileFeatures(t *testing.T) {
	lot := func() *descriptorpb.FileDescriptorProto {
		return file("t/lot.proto", entity("Lot", true, []*descriptorpb.FieldDescriptorProto{key("id", 1), plain("name", 2)}))
	}
	contract := func(t *testing.T, f *descriptorpb.FileDescriptorProto) string {
		t.Helper()
		res := run(t, f)
		require.Empty(t, res.GetError())
		require.Len(t, res.GetFile(), 1)
		return res.GetFile()[0].GetContent()
	}

	plainContract := contract(t, lot())
	require.NotContains(t, plainContract, "features")

	t.Run("presence alone is not carried", func(t *testing.T) {
		fs := &descriptorpb.FeatureSet{}
		fs.FieldPresence = descriptorpb.FeatureSet_IMPLICIT.Enum()
		require.Equal(t, plainContract, contract(t, withFeatures(lot(), fs)))
	})

	t.Run("every other is, in the order of their numbers", func(t *testing.T) {
		fs := &descriptorpb.FeatureSet{}
		fs.FieldPresence = descriptorpb.FeatureSet_IMPLICIT.Enum()
		fs.JsonFormat = descriptorpb.FeatureSet_LEGACY_BEST_EFFORT.Enum()
		fs.EnumType = descriptorpb.FeatureSet_CLOSED.Enum()
		fs.Utf8Validation = descriptorpb.FeatureSet_NONE.Enum()
		src := contract(t, withFeatures(lot(), fs))
		require.Contains(t, src, strings.Join([]string{
			"option features.enum_type = CLOSED;",
			"option features.utf8_validation = NONE;",
			"option features.json_format = LEGACY_BEST_EFFORT;",
			`option go_package = "example.com/t";`,
		}, "\n"))
		require.NotContains(t, src, "option features.field_presence")
	})

	t.Run("a feature of an extension, with its import", func(t *testing.T) {
		fs := &descriptorpb.FeatureSet{}
		proto.SetExtension(fs, gofeaturespb.E_Go, &gofeaturespb.GoFeatures{
			ApiLevel: gofeaturespb.GoFeatures_API_OPAQUE.Enum(),
		})
		f := withFeatures(lot(), fs)
		f.Dependency = append(f.Dependency, "google/protobuf/go_features.proto")
		src := contract(t, f)
		require.Contains(t, src, `import "google/protobuf/go_features.proto";`)
		require.Contains(t, src, "option features.(pb.go).api_level = API_OPAQUE;\n")
	})
}

// What a contract cannot say of its schema file's features is refused, naming
// the file and the feature.
func TestFileFeaturesRefused(t *testing.T) {
	lot := func() *descriptorpb.FileDescriptorProto {
		return file("t/lot.proto", entity("Lot", true, []*descriptorpb.FieldDescriptorProto{key("id", 1)}))
	}

	t.Run("one the contract's edition does not have", func(t *testing.T) {
		fs := &descriptorpb.FeatureSet{}
		fs.EnforceNamingStyle = descriptorpb.FeatureSet_STYLE2024.Enum()
		err := refuses(t, withFeatures(lot(), fs))
		require.Contains(t, err, "t/lot.proto: option features.enforce_naming_style: the feature is introduced in EDITION_2024, and a contract is written in EDITION_2023: leave it out of the schema file")
	})

	t.Run("one the plugin cannot read", func(t *testing.T) {
		fs := &descriptorpb.FeatureSet{}
		// An extension of number 9995 that nothing in this plugin declares.
		fs.ProtoReflect().SetUnknown(protowire.AppendVarint(protowire.AppendTag(nil, 9995, protowire.VarintType), 1))
		err := refuses(t, withFeatures(lot(), fs))
		require.Contains(t, err, "t/lot.proto: a feature under option features is one this plugin cannot read, so the contract cannot say it")
	})
}

// The members a message of the contract has of its own, beside the entity's
// props, as they stand: read off the contract written for a probe entity.
func TestContractMembers(t *testing.T) {
	require.Equal(t, []app.Members{
		{Message: "AddRequest"},
		{Message: "Select", Names: []string{"all"}},
		{Message: "PatchRequest", Names: []string{"ref"}, Forms: []string{"_null", "_force"}},
	}, app.ContractMembers())
}

func nullable(name string, number int32) *descriptorpb.FieldDescriptorProto {
	return field(name, number, descriptorpb.FieldDescriptorProto_TYPE_STRING, ormpb.FieldOptions_builder{Nullable: proto.Bool(true)}.Build())
}

// implicit is a field of implicit presence, which is not nullable.
func implicit(name string, number int32) *descriptorpb.FieldDescriptorProto {
	f := plain(name, number)
	f.Options.Features = &descriptorpb.FeatureSet{FieldPresence: descriptorpb.FeatureSet_IMPLICIT.Enum()}
	return f
}

func immutable(name string, number int32) *descriptorpb.FieldDescriptorProto {
	return field(name, number, descriptorpb.FieldDescriptorProto_TYPE_STRING, ormpb.FieldOptions_builder{Immutable: proto.Bool(true)}.Build())
}

func version(name string, number int32) *descriptorpb.FieldDescriptorProto {
	f := field(name, number, descriptorpb.FieldDescriptorProto_TYPE_MESSAGE, ormpb.FieldOptions_builder{Version: &ormpb.VersionOptions{}}.Build())
	f.TypeName = proto.String(".google.protobuf.Timestamp")
	return f
}

// withTime is the file `f` importing the timestamp a version field is.
func withTime(f *descriptorpb.FileDescriptorProto) *descriptorpb.FileDescriptorProto {
	f.Dependency = append(f.Dependency, "google/protobuf/timestamp.proto")
	return f
}

// A prop named as a member a message of the contract has already is refused,
// by name, whatever verbs the entity asks for: the entities here ask for none.
func TestMemberNamesRefused(t *testing.T) {
	t.Run("ref, in the PatchRequest", func(t *testing.T) {
		err := refuses(t, file("t/lot.proto", entity("Lot", false,
			[]*descriptorpb.FieldDescriptorProto{key("id", 1), plain("ref", 2)},
		)))
		require.Contains(t, err, "t.Lot.ref: the generated LotPatchRequest has a member named ref already; name the field otherwise")
	})

	t.Run("all, in the Select", func(t *testing.T) {
		err := refuses(t, file("t/lot.proto", entity("Lot", false,
			[]*descriptorpb.FieldDescriptorProto{key("id", 1), plain("all", 2)},
		)))
		require.Contains(t, err, "t.Lot.all: the generated LotSelect has a member named all already; name the field otherwise")
	})

	t.Run("a nullable prop's companion", func(t *testing.T) {
		err := refuses(t, file("t/lot.proto", entity("Lot", false,
			[]*descriptorpb.FieldDescriptorProto{key("id", 1), nullable("note", 2), plain("note_null", 3)},
		)))
		require.Contains(t, err, "t.Lot.note_null: the generated LotPatchRequest has a member named note_null already; name the field otherwise")
	})

	t.Run("the version's companion", func(t *testing.T) {
		err := refuses(t, withTime(file("t/lot.proto", entity("Lot", false,
			[]*descriptorpb.FieldDescriptorProto{key("id", 1), version("date_updated", 2), plain("date_updated_force", 3)},
		))))
		require.Contains(t, err, "t.Lot.date_updated_force: the generated LotPatchRequest has a member named date_updated_force already; name the field otherwise")
	})

	t.Run("every clash at once", func(t *testing.T) {
		err := refuses(t, file("t/lot.proto",
			entity("Lot", true, []*descriptorpb.FieldDescriptorProto{key("id", 1), plain("ref", 2), plain("all", 3)}),
			entity("Box", false, []*descriptorpb.FieldDescriptorProto{key("id", 1), plain("all", 2)}),
		))
		require.Contains(t, err, "t.Lot.ref: the generated LotPatchRequest has a member named ref already")
		require.Contains(t, err, "t.Lot.all: the generated LotSelect has a member named all already")
		require.Contains(t, err, "t.Box.all: the generated BoxSelect has a member named all already")
	})
}

// A prop of a member's name that is not written beside the member meets
// nothing, and is written as it was.
func TestMemberNamesNotMet(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fields []*descriptorpb.FieldDescriptorProto
	}{
		// The key is never in a PatchRequest, and is the Select's `all`.
		{"the key named ref", []*descriptorpb.FieldDescriptorProto{key("ref", 1)}},
		{"the key named all", []*descriptorpb.FieldDescriptorProto{key("all", 1)}},
		// An immutable field is not in the PatchRequest.
		{"an immutable field named ref", []*descriptorpb.FieldDescriptorProto{key("id", 1), immutable("ref", 2)}},
		// A field that is not nullable has no `_null` for another to meet.
		{"a companion's name beside a field that has none", []*descriptorpb.FieldDescriptorProto{key("id", 1), implicit("note", 2), plain("note_null", 3)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := run(t, file("t/lot.proto", entity("Lot", true, tc.fields)))
			require.Empty(t, res.GetError())
			require.Len(t, res.GetFile(), 1)
		})
	}
}

// message is a message that is no entity.
func message(name string) *descriptorpb.DescriptorProto {
	return &descriptorpb.DescriptorProto{Name: proto.String(name)}
}

// everyVerb is an entity that asks for every verb.
func everyVerb(name string) *descriptorpb.DescriptorProto {
	m := entity(name, true, []*descriptorpb.FieldDescriptorProto{key("id", 1)})
	proto.SetExtension(m.Options, ormpb.E_Message, ormpb.MessageOptions_builder{
		Rpc: ormpb.RpcOptions_builder{
			Add:   ormpb.RpcAdd_builder{Many: &ormpb.RpcAddMany{}}.Build(),
			Get:   &ormpb.RpcGet{},
			Patch: &ormpb.RpcPatch{},
			Apply: &ormpb.RpcApply{},
			Erase: &ormpb.RpcErase{},
		}.Build(),
	}.Build())
	return m
}

// A name a contract takes in its package that something else has already is
// refused, naming both: the compiler would report the schema's file, which
// says nothing of a generator.
func TestNamesRefused(t *testing.T) {
	for _, suffix := range []string{
		"Ref", "Select", "AddRequest", "AddManyRequest", "AddManyResponse",
		"GetRequest", "PatchRequest", "ApplyRequest", "EraseResponse",
	} {
		t.Run("a declared message named User"+suffix, func(t *testing.T) {
			err := refuses(t, file("t/user.proto", everyVerb("User"), message("User"+suffix)))
			require.Contains(t, err, "t.User: the generated message t.User"+suffix+" has the name of the message declared in t/user.proto: name one of them otherwise")
		})
	}

	t.Run("a declared message named as the service", func(t *testing.T) {
		err := refuses(t, file("t/user.proto", everyVerb("User"), message("UserService")))
		require.Contains(t, err, "t.User: the generated service t.UserService has the name of the message declared in t/user.proto: name one of them otherwise")
	})

	t.Run("another entity", func(t *testing.T) {
		err := refuses(t, file("t/user.proto", everyVerb("User"), everyVerb("UserRef")))
		require.Contains(t, err, "t.User: the generated message t.UserRef has the name of the message declared in t/user.proto")
	})

	t.Run("a value of an enum, which is named beside it", func(t *testing.T) {
		f := file("t/user.proto", everyVerb("User"))
		f.EnumType = []*descriptorpb.EnumDescriptorProto{{
			Name:  proto.String("Kind"),
			Value: []*descriptorpb.EnumValueDescriptorProto{{Name: proto.String("UserRef"), Number: proto.Int32(0)}},
		}}
		err := refuses(t, f)
		require.Contains(t, err, "t.User: the generated message t.UserRef has the name of the value of enum t.Kind declared in t/user.proto")
	})

	t.Run("a declaration of another file of the package", func(t *testing.T) {
		res := run(t, file("t/user.proto", everyVerb("User")), file("t/other.proto", message("UserRef")))
		require.Contains(t, res.GetError(), "t.User: the generated message t.UserRef has the name of the message declared in t/other.proto")
		require.Empty(t, res.GetFile())
	})

	owner := plain("owner", 2)
	user := entity("User", true, []*descriptorpb.FieldDescriptorProto{key("id", 1), owner}, index("owner_ref", true, owner))
	byOwner := entity("UserRefByOwner", true, []*descriptorpb.FieldDescriptorProto{key("id", 1)})

	t.Run("two generated messages", func(t *testing.T) {
		err := refuses(t, file("t/user.proto", user, byOwner))
		require.Contains(t, err, `t.UserRefByOwner: the generated message t.UserRefByOwnerRef has the name of the message generated for t.User: index "owner_ref": name one of them otherwise`)
	})

	t.Run("two generated messages, of two files", func(t *testing.T) {
		res := run(t, file("t/by_owner.proto", byOwner), file("t/user.proto", user))
		require.Contains(t, res.GetError(), `t.User: index "owner_ref": the generated message t.UserRefByOwnerRef has the name of the message generated for t.UserRefByOwner: name one of them otherwise`)
		require.Empty(t, res.GetFile())
	})
}

// A name nothing else has is written as it was.
func TestNamesNotMet(t *testing.T) {
	user := func() *descriptorpb.FileDescriptorProto { return file("t/user.proto", everyVerb("User")) }
	alone := run(t, user())
	require.Empty(t, alone.GetError())
	contract := alone.GetFile()[0].GetContent()

	// written is what the plugin writes for user.proto beside the other file.
	written := func(t *testing.T, other *descriptorpb.FileDescriptorProto) string {
		t.Helper()
		res := run(t, user(), other)
		require.Empty(t, res.GetError())
		for _, f := range res.GetFile() {
			if f.GetName() == "t/user_svc.g.proto" {
				return f.GetContent()
			}
		}
		t.Fatal("no contract for user.proto")
		return ""
	}

	t.Run("a message of another package", func(t *testing.T) {
		f := file("u/user.proto", message("UserRef"))
		f.Package = proto.String("u")
		require.Equal(t, contract, written(t, f))
	})

	t.Run("a message nothing written is named as", func(t *testing.T) {
		res := run(t, file("t/user.proto",
			entity("User", false, []*descriptorpb.FieldDescriptorProto{key("id", 1)}),
			message("UserRef"), message("UserSelect"),
		))
		require.Empty(t, res.GetError())
		require.Len(t, res.GetFile(), 1)
	})

	// The contracts of the last run are among the inputs of the next where
	// nothing leaves them out, and are not another's names.
	for _, path := range []string{"t/user_svc.g.proto", "gen/t/user_svc.g.proto"} {
		t.Run("the contract of an earlier run at "+path, func(t *testing.T) {
			earlier := file(path, message("UserRef"), message("UserSelect"))
			earlier.Service = []*descriptorpb.ServiceDescriptorProto{{Name: proto.String("UserService")}}
			require.Equal(t, contract, written(t, earlier))
		})
	}
}

// A message field of DELIMITED encoding is written as its message type,
// whether the field says the encoding or its file does. That the contract
// compiles is `buf build`'s to say, of proto/apptest/delimited.proto.
func TestDelimitedField(t *testing.T) {
	contract := func(t *testing.T, onField, onFile *descriptorpb.FeatureSet) string {
		t.Helper()
		at := field("at", 2, descriptorpb.FieldDescriptorProto_TYPE_MESSAGE, ormpb.FieldOptions_builder{Type: ormpb.Type_TYPE_TIME.Enum(), Unique: proto.Bool(true)}.Build())
		at.TypeName = proto.String(".google.protobuf.Timestamp")
		at.Options.Features = onField
		f := withTime(file("t/lot.proto", everyVerb("Lot")))
		f.MessageType[0].Field = append(f.MessageType[0].Field, at)
		res := run(t, withFeatures(f, onFile))
		require.Empty(t, res.GetError())
		require.Len(t, res.GetFile(), 1)
		return res.GetFile()[0].GetContent()
	}
	delimited := &descriptorpb.FeatureSet{MessageEncoding: descriptorpb.FeatureSet_DELIMITED.Enum()}

	prefixed := contract(t, nil, nil)
	// The reference, the AddRequest and the PatchRequest.
	require.Equal(t, 3, strings.Count(prefixed, "google.protobuf.Timestamp at = "))

	t.Run("on the field", func(t *testing.T) {
		require.Equal(t, prefixed, contract(t, delimited, nil))
	})

	t.Run("on the file, whose contract says it too", func(t *testing.T) {
		option := "option features.message_encoding = DELIMITED;\n"
		src := contract(t, nil, delimited)
		require.Contains(t, src, option)
		require.Equal(t, prefixed, strings.Replace(src, option, "", 1))
	})
}
