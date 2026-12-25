package apptest_test

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"text/template"

	"github.com/protobuf-orm/protobuf-orm/graph"
	"github.com/protobuf-orm/protobuf-orm/graph/gogen"
	"github.com/protobuf-orm/protoc-gen-orm-service/app"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"

	// Registers the fixtures the generator runs on.
	_ "github.com/protobuf-orm/protoc-gen-orm-service/internal/apptest"
)

// The fixtures under proto/apptest, named explicitly rather than swept out of
// the registry: this package is generated into an ignored directory, so a
// fixture that was removed can leave its .pb.go behind, and a sweep would feed
// the generator a source that no longer exists.
var fixtures = []string{
	"apptest/course.proto",
	"apptest/edge.proto",
	"apptest/field.proto",
	"apptest/grade.proto",
	"apptest/identifier.proto",
	"apptest/index.proto",
	"apptest/json.proto",
	"apptest/need.proto",
	"apptest/tenant.proto",
	"apptest/tree.proto",
	"apptest/user.proto",
}

// generate runs the plugin over the fixtures the way `buf generate` does, and
// returns the generated files by path. Descriptors come from the global
// registry, so this needs no toolchain beyond the Go one.
func generate(t *testing.T) map[string]string {
	t.Helper()
	x := require.New(t)

	// protogen requires a file to appear after everything it imports.
	seen := map[string]bool{}
	fds := []*descriptorpb.FileDescriptorProto{}
	var collect func(fd protoreflect.FileDescriptor)
	collect = func(fd protoreflect.FileDescriptor) {
		if seen[fd.Path()] {
			return
		}
		seen[fd.Path()] = true

		imports := fd.Imports()
		for i := range imports.Len() {
			collect(imports.Get(i).FileDescriptor)
		}
		fds = append(fds, protodesc.ToFileDescriptorProto(fd))
	}
	for _, path := range fixtures {
		fd, err := protoregistry.GlobalFiles.FindFileByPath(path)
		x.NoError(err, "run `buf generate` to build the fixtures")
		collect(fd)
	}

	p, err := protogen.Options{}.New(&pluginpb.CodeGeneratorRequest{
		FileToGenerate: fixtures,
		Parameter:      proto.String("namer={{.Name}}_svc.g.proto"),
		ProtoFile:      fds,
	})
	x.NoError(err)
	p.SupportedEditionsMinimum = descriptorpb.Edition_EDITION_PROTO2
	p.SupportedEditionsMaximum = descriptorpb.Edition_EDITION_MAX

	ctx := context.Background()
	g := graph.NewGraph()
	x.NoError(gogen.ParseFiles(ctx, g, p.Files))

	a, err := app.New(app.WithNamer(template.Must(
		template.New("namer").Parse("{{.Name}}_svc.g.proto"),
	)))
	x.NoError(err)
	x.NoError(a.Run(ctx, p, g))

	res := p.Response()
	x.Nil(res.Error, res.GetError())

	files := map[string]string{}
	for _, f := range res.File {
		files[f.GetName()] = f.GetContent()
	}

	return files
}

func TestRpcApply(t *testing.T) {
	x := require.New(t)

	files := generate(t)
	src, ok := files["apptest/user_svc.g.proto"]
	x.True(ok, "generated: %v", slices.Sorted(maps.Keys(files)))

	x.Contains(src, `import "patch/patch.proto";`)
	x.Contains(src, "\trpc Apply(UserApplyRequest) returns (User);\n")

	// The document carries the operations, so the request only says which
	// entity they apply to.
	x.Contains(src, strings.Join([]string{
		"message UserApplyRequest {",
		"\tUserRef ref = 1;",
		"\tpatch.Patch patch = 2;",
		"}",
	}, "\n"))
}

// block answers the body of the top-level definition that opens with head, or
// fails the test when there is none.
func block(t *testing.T, src string, head string) string {
	t.Helper()
	start := strings.Index(src, head+" {")
	require.NotEqual(t, -1, start, "%s not found", head)
	return strings.SplitN(src[start:], "\n}", 2)[0]
}

// No verb brings another: Patch is there without Apply where only `patch` is
// asked for, and the contract has nothing of Apply's.
func TestRpcPatchWithoutApply(t *testing.T) {
	x := require.New(t)

	files := generate(t)
	src, ok := files["apptest/identifier_svc.g.proto"]
	x.True(ok, "generated: %v", slices.Sorted(maps.Keys(files)))

	x.Contains(src, "\trpc Patch(IdentifierPatchRequest) returns (Identifier);\n")
	x.Contains(src, "message IdentifierPatchRequest {")
	x.NotContains(src, "rpc Apply(")
	x.NotContains(src, "ApplyRequest")
	x.NotContains(src, `import "patch/patch.proto";`)

	// And beside an entity of the same file that has Apply.
	svc := block(t, files["apptest/tenant_svc.g.proto"], "service TenantService")
	x.Contains(svc, "rpc Patch(TenantPatchRequest)")
	x.NotContains(svc, "rpc Apply(")
	x.NotContains(files["apptest/tenant_svc.g.proto"], "TenantApplyRequest")
}

// Apply is there without Patch where only `apply` is asked for: its request,
// the Ref it names and the patch document's import, and no PatchRequest.
func TestRpcApplyWithoutPatch(t *testing.T) {
	x := require.New(t)

	files := generate(t)
	src, ok := files["apptest/tenant_svc.g.proto"]
	x.True(ok, "generated: %v", slices.Sorted(maps.Keys(files)))

	svc := block(t, src, "service PreferenceService")
	x.Contains(svc, "\trpc Apply(PreferenceApplyRequest) returns (Preference);")
	x.NotContains(svc, "rpc Patch(")

	x.Contains(src, `import "patch/patch.proto";`)
	x.Contains(src, strings.Join([]string{
		"message PreferenceApplyRequest {",
		"\tPreferenceRef ref = 1;",
		"\tpatch.Patch patch = 2;",
		"}",
	}, "\n"))
	x.Contains(src, "message PreferenceRef {")
	x.NotContains(src, "PreferencePatchRequest")
}

// AddMany is a list of the entity's own AddRequest in and the rows out, so that
// an item is an Add's request field for field, and the comment says the most
// one call carries.
func TestRpcAddMany(t *testing.T) {
	x := require.New(t)

	files := generate(t)
	src, ok := files["apptest/user_svc.g.proto"]
	x.True(ok, "generated: %v", slices.Sorted(maps.Keys(files)))

	x.Contains(src, strings.Join([]string{
		"\t// AddMany creates up to 200 new User rows in one call, all of them or none",
		"\trpc AddMany(UserAddManyRequest) returns (UserAddManyResponse);",
	}, "\n"))
	x.Contains(src, strings.Join([]string{
		"message UserAddManyRequest {",
		"\trepeated UserAddRequest items = 1;",
		"}",
	}, "\n"))
	x.Contains(src, strings.Join([]string{
		"message UserAddManyResponse {",
		"\trepeated User items = 1;",
		"}",
	}, "\n"))
}

// And only where the entity asked for it: an Add alone is no AddMany.
func TestRpcAddManyIsAskedFor(t *testing.T) {
	x := require.New(t)

	files := generate(t)
	for path, src := range files {
		if path == "apptest/user_svc.g.proto" {
			continue
		}
		x.NotContains(src, "AddMany", "%s has an AddMany it did not ask for", path)
	}
	x.Contains(files["apptest/tenant_svc.g.proto"], "rpc Add(")
}

// An entity with an edge to its own type selects the far end the same way it
// selects itself, and two entities of one file with edges to each other each
// select the other. Generating either used to recurse until the stack ran out.
func TestSelectContainsItself(t *testing.T) {
	x := require.New(t)

	files := generate(t)
	src, ok := files["apptest/tree_svc.g.proto"]
	x.True(ok, "generated: %v", slices.Sorted(maps.Keys(files)))

	x.Contains(src, strings.Join([]string{
		"message NodeSelect {",
		"\tbool all = 1;",
		"\tNodeSelect parent = 16;",
		"}",
	}, "\n"))
	x.Contains(src, "\tRightSelect right = 16;\n")
	x.Contains(src, "\tLeftSelect left = 16;\n")

	// Written once, by the entity it belongs to.
	x.Equal(1, strings.Count(src, "message NodeSelect {"))
	x.NotContains(src, `import "apptest/tree_svc.g.proto";`, "a file does not import itself")
}

// A UUID can be named subject; its semantic type survives every generated
// copy. An explicitly ordinary bytes field keeps that type even with an _id
// suffix, while storage ownership and defaults stay on the entity.
func TestDeclaredFieldTypesSurviveGeneration(t *testing.T) {
	files := generate(t)
	src := files["apptest/identifier_svc.g.proto"]
	require.Contains(t, src, `import "orm.proto";`)
	for _, name := range []string{"IdentifierAddRequest", "IdentifierPatchRequest", "IdentifierRef", "IdentifierRefByScope"} {
		start := strings.Index(src, "message "+name+" {")
		require.NotEqual(t, -1, start)
		body := strings.SplitN(src[start:], "\n}", 2)[0]
		require.Contains(t, body, "TYPE_UUID", name)
		require.NotContains(t, body, "unique:", name)
		require.NotContains(t, body, "key:", name)
		require.NotContains(t, body, "default:", name)
	}
	require.Equal(t, 8, strings.Count(src, "TYPE_UUID"), "UUIDs in Add, Patch, scalar Ref and composite Ref")
	require.Equal(t, 2, strings.Count(src, "TYPE_BYTES"), "ordinary bytes in Add and Patch")
}

// A hidden index is written to the schema but is not a way to name a row: it
// has no member in the reference and no message of its own, and so it does
// not meet the index that begins with the same field. A disabled index is not
// there at all.
func TestRefLeavesOutHiddenIndex(t *testing.T) {
	x := require.New(t)

	files := generate(t)
	src, ok := files["apptest/index_svc.g.proto"]
	x.True(ok, "generated: %v", slices.Sorted(maps.Keys(files)))

	x.Contains(src, strings.Join([]string{
		"message LotRef {",
		"\toneof key {",
		"\t\tstring id = 1;",
		"\t\tLotRefByOrdinal ordinal = 2;",
		"\t}",
		"}",
	}, "\n"))
	x.Contains(src, "message LotRefByOrdinal {")
	x.NotContains(src, "LotRefBySerial")
	x.NotContains(src, "LotRefByProduct")
	x.Equal(1, strings.Count(src, "message LotRefBy"), "one RefBy message, for the one index there")
}

// A schema file whose JSON names are best effort has two fields `x` and `x_`
// of one JSON name, and so does its contract, which takes the file's features
// but presence: the reference by the index over both, and the requests,
// compile as the schema does (`buf generate` compiles the committed contract).
func TestContractTakesFileFeatures(t *testing.T) {
	x := require.New(t)

	files := generate(t)
	src, ok := files["apptest/json_svc.g.proto"]
	x.True(ok, "generated: %v", slices.Sorted(maps.Keys(files)))

	x.Contains(src, strings.Join([]string{
		"option features.json_format = LEGACY_BEST_EFFORT;",
		`option go_package = "github.com/protobuf-orm/protoc-gen-orm-service/internal/apptest";`,
	}, "\n"))
	x.Contains(src, strings.Join([]string{
		"message PointRefByXs {",
		"\tstring x = 2;",
		"\tstring x_ = 3;",
		"}",
	}, "\n"))

	// The schema files that say presence alone say no feature in theirs.
	for _, path := range []string{"apptest/user_svc.g.proto", "apptest/tenant_svc.g.proto"} {
		x.NotContains(files[path], "option features.", path)
	}
}

// An entity keyed by an enum another file declares, with an index part of
// another enum of that file and a map whose values are the first, has a
// contract that imports the file that declares them, once: the file of a type
// is the one that declares it, not the one whose field names it.
func TestContractImportsDeclaringFile(t *testing.T) {
	x := require.New(t)

	files := generate(t)
	src, ok := files["apptest/course_svc.g.proto"]
	x.True(ok, "generated: %v", slices.Sorted(maps.Keys(files)))
	x.NotContains(files, "apptest/grade_svc.g.proto", "a file of no entity has no contract")

	x.Contains(src, strings.Join([]string{
		`import "apptest/course.proto";`,
		`import "apptest/grade.proto";`,
		"",
	}, "\n"))
	x.Equal(1, strings.Count(src, `import "apptest/grade.proto";`))

	x.Contains(block(t, src, "message CourseRef"), "\t\tGrade grade = 1;")
	x.Contains(block(t, src, "message CourseRefBySlot"), "\tTrack track = 2;")
	for _, name := range []string{"CourseAddRequest", "CoursePatchRequest"} {
		body := block(t, src, "message "+name)
		x.Contains(body, "Track track = ", name)
		x.Contains(body, "map<string, apptest.Grade> prerequisites = ", name)
	}
}
