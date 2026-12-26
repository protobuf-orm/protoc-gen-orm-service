package app

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/protobuf-orm/protobuf-orm/graph"
	"github.com/protobuf-orm/protoc-gen-orm-service/internal/ast"
	"google.golang.org/protobuf/compiler/protogen"
)

type work struct {
	// path to source proto file -> path to its contract, whichever run writes
	// it. See [App.contractPath].
	contractPath func(src string) (string, error)

	// type -> path
	// e.g. "google.protobuf.Timestamp" -> "google/protobuf/timestamp.proto"
	imports map[string]string
	msgs    map[string]ast.Message

	// The messages being defined, by name, while their bodies are written.
	// See [fileWork.defineMsg].
	defining map[string]bool

	// path to source proto file -> file structure
	files map[string]*ast.File

	// path to source proto file -> what is written for it: the files of this
	// run, and the others an edge needed something of. See [work.targetHas].
	contracts map[string]contract

	// What could not be written where a message is defined, which has nowhere
	// else to say it; [App.Run] answers them as its error, so that nothing is
	// written. See [fileWork.xMsgRef].
	errs []error

	// The names the contracts take in their packages. See [work.refuseNames].
	claims []claim
}

func newWork(contractPath func(src string) (string, error)) *work {
	return &work{
		contractPath: contractPath,

		imports:  map[string]string{},
		msgs:     map[string]ast.Message{},
		defining: map[string]bool{},

		files: map[string]*ast.File{},

		contracts: map[string]contract{},
	}
}

type fileWork struct {
	root   *work
	entity graph.Entity

	imports map[string]string
	msgs    map[string]ast.Message

	names []string
	rpcs  []ast.ServiceBody

	// What the messages above name of the entities the edges point at, and how
	// many of them [contract.fill] has seen to.
	needs  []need
	filled int
}

// targetImport is what the key of an import begins with where it is the
// contract of an edge's target that is imported, and not a file for a type.
const targetImport = "_"

func (w *work) newFileWork(entity graph.Entity) *fileWork {
	fw := &fileWork{
		root:   w,
		entity: entity,

		imports: map[string]string{},
		msgs:    map[string]ast.Message{},

		names: []string{},
		rpcs:  []ast.ServiceBody{},
	}

	w.imports[string(entity.FullName())] = entity.Path()
	w.msgs[string(entity.FullName())] = ast.Message{}

	return fw
}

func (w *work) newFile(src *protogen.File, entity graph.Entity) *ast.File {
	path := src.Desc.Path()
	f, ok := w.files[path]
	if ok {
		if f.Package != entity.Package() {
			panic("entities are not in the same file")
		}

		return f
	}

	// The schema file's features, but presence: see [fileFeatures]. What
	// cannot be carried is said on the work, which [App.Run] answers as its
	// error, so that nothing is written.
	features, imports, err := fileFeatures(src)
	if err != nil {
		w.errs = append(w.errs, err)
	}

	f = &ast.File{
		Edition: ast.Edition2023,
		Package: string(entity.Package()),
		Options: append(features, ast.Option{
			Known: true,
			Name:  "go_package",
			Value: ast.String(src.GoImportPath),
		}),
		Defs: []ast.TopLevelDef{},
	}
	for _, v := range imports {
		f.Imports = append(f.Imports, ast.Import{Name: v})
	}
	w.files[path] = f

	return f
}

// path answers where the entity's contract is written. A namer that cannot say
// is an error where the contract is to be written, or where an edge points at
// it ([fileWork.withEntity]), and not here.
func (w *fileWork) path() string {
	p, _ := w.root.contractPath(w.entity.Path())
	return p
}

// withEntity references message which defined by the entity the given edge
// points at.
//
// An entity that lands in this same output file is referenced without an
// import. That is only reachable when one source file declares more than one
// entity and one of them holds an edge to another, so both are generated into
// one file -- and a file that imports itself is a cycle the compiler refuses.
//
// Any other is imported from the contract the namer gives its schema file,
// which this run may not be the one to write.
func (w *fileWork) withEntity(e graph.Edge) *fileWork {
	v := e.Target()
	if v.Path() != w.entity.Path() {
		p, err := w.root.contractPath(v.Path())
		if err != nil {
			w.root.errs = append(w.root.errs, fmt.Errorf("%s: the contract of %s, which the edge points at: %w", e.FullName(), v.FullName(), err))
		} else if p == w.path() {
			// The import would be of the contract itself, and the name of
			// nothing in it.
			w.root.errs = append(w.root.errs, fmt.Errorf("%s: %w", e.FullName(), errOneOutput(p, v.Path(), w.entity.Path())))
		} else {
			w.imports[targetImport+string(v.FullName())] = p
		}
	}

	return w.root.newFileWork(v)
}

func (w *fileWork) useEntityType(v graph.Entity) string {
	t := string(v.FullName())
	w.root.imports[t] = v.Path()
	w.imports[t] = v.Path()

	return t
}

func (w *fileWork) useFieldType(v graph.Field) string {
	t, p := ProtoType(v)
	if len(p) > 0 {
		w.root.imports[t] = p
		w.imports[t] = p
	}
	return t
}

func (w *fileWork) useType(p string, fullname string) string {
	w.root.imports[fullname] = p
	w.imports[fullname] = p
	return fullname
}

func (w *fileWork) defineMsg(name string, f func(m *ast.Message)) ast.Message {
	name = nameMsg(w.entity, name)
	m, ok := w.msgs[name]
	if ok {
		return m
	}

	// Asked for again while its own body is being written: an entity with an
	// edge to its own type, whose Select selects the parent the same way, or
	// two entities in one file with edges to each other. A message may
	// contain itself, so what the reference needs is the name, and the
	// definition already in progress is the one that is emitted.
	//
	// It is kept on the root rather than on this fileWork because the second
	// ask comes through another one: [fileWork.withEntity] makes a fresh
	// fileWork for every reference, so a cache on this one never sees it --
	// which is why the recursion did not end.
	if w.root.defining[name] {
		return ast.Message{Name: name}
	}
	w.root.defining[name] = true
	defer delete(w.root.defining, name)

	m = ast.Message{
		Name: name,
		Body: []ast.MessageBody{},
	}

	f(&m)
	if m.Name != name {
		panic("do not alter tht name")
	}

	w.root.imports[name] = w.path()
	w.root.msgs[name] = m
	w.msgs[name] = m
	w.names = append(w.names, name)

	return m
}

func (w *fileWork) defineRpc(comment ast.Comment, v ast.Rpc) ast.Rpc {
	if _, ok := w.root.imports[v.RequestType]; !ok {
		panic(fmt.Sprintf("request type not found: %s", v.RequestType))
	}
	if _, ok := w.root.imports[v.ResponseType]; !ok {
		panic(fmt.Sprintf("response type not found: %s", v.ResponseType))
	}

	w.rpcs = append(w.rpcs, comment)
	w.rpcs = append(w.rpcs, v)

	return v
}

// ask writes what the verbs of the entity ask for. It is put in a file by
// [work.write], after what the edges of the file need is there as well.
func (w *work) ask(entity graph.Entity) (*fileWork, error) {
	fw := w.newFileWork(entity)

	rpcs := entity.Rpcs()
	if rpcs.HasAdd() {
		fw.xRpcAdd()
	}
	if rpcs.HasAddMany() {
		fw.xRpcAddMany()
	}
	if rpcs.HasGet() {
		fw.xRpcGet()
	}
	if rpcs.HasPatch() {
		// The request's numbering is arithmetic on the entity's, and the
		// arithmetic can collide -- with `ref`, which borrows the key's number,
		// or with protobuf's reserved band. Ask before emitting: a duplicate
		// number surfaces here, naming the entity, instead of as a parse error
		// in a generated file nobody wrote.
		if _, err := graph.PatchLayout(entity); err != nil {
			return nil, err
		}

		fw.xRpcPatch()
	}
	if rpcs.HasApply() {
		// Apply is a verb of its own, there when `apply` asks for it and not
		// because Patch is: the two update an existing entity, but each is
		// asked for alone. Apply's request is a ref and a patch document, so
		// it needs nothing of the PatchRequest's layout.
		fw.xRpcApply()
	}
	if rpcs.HasErase() {
		fw.xRpcErase()
	}

	return fw, nil
}

func (w *work) write(f *ast.File, fw *fileWork) {
	f.Defs = append(f.Defs, ast.Service{
		Name: fw.entity.Name() + "Service",
		Body: fw.rpcs,
	})

	imports := slices.Collect(maps.Values(fw.imports))
	slices.SortFunc(imports, strings.Compare)
	for _, v := range imports {
		f.Imports = append(f.Imports, ast.Import{Name: v})
	}

	for _, name := range fw.names {
		v, ok := fw.msgs[name]
		if !ok {
			panic(fmt.Sprintf("message not found: %s", name))
		}
		f.Defs = append(f.Defs, v)
	}
}

func nameMsg(v graph.Entity, name string) string {
	pkg := v.FullName().Parent()
	return string(pkg.Append(v.FullName().Name())) + name
}
