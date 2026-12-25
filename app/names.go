package app

import (
	"errors"
	"fmt"
	"strings"

	"github.com/protobuf-orm/protobuf-orm/graph"
	"github.com/protobuf-orm/protoc-gen-orm-service/internal/ast"
	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// claim is a name a contract of this run takes in its package: a message or
// the service written for the entity.
type claim struct {
	entity graph.Entity
	kind   string
	name   protoreflect.FullName
}

// claim records the names of what was written for the entity, to be asked
// about once every contract is written. See [work.refuseNames].
func (w *work) claim(entity graph.Entity, defs []ast.TopLevelDef) {
	for _, d := range defs {
		switch d := d.(type) {
		case ast.Message:
			w.claims = append(w.claims, claim{entity, "message", protoreflect.FullName(d.Name)})
		case ast.Service:
			w.claims = append(w.claims, claim{entity, "service", entity.FullName().Parent().Append(protoreflect.Name(d.Name))})
		}
	}
}

// refuseNames answers every name a contract takes that something else has
// already, a declaration of the schema or another entity's contract, or nil.
// The names are the entity's and a suffix, so the schema's author picks them
// without seeing them, and the compiler reports a clash as a duplicate in
// whichever file it reads second: often the schema, which says nothing of a
// generator.
//
// What is asked about is what was written and not what could be: an entity
// that asks for no Get has no `<Entity>Select` for a message to meet. This is
// unlike [refuseMembers], for a name here is another's to have.
//
// `written` are the paths of the contracts of this run. The declarations of
// one that is there from an earlier run are what this run writes again, and
// are no one else's.
func (w *work) refuseNames(files []*protogen.File, written []string) error {
	declared := map[protoreflect.FullName]string{}
	for _, f := range files {
		if !isWritten(f.Desc.Path(), written) {
			declarations(f.Desc, declared)
		}
	}

	errs := []error{}
	first := map[protoreflect.FullName]claim{}
	for _, c := range w.claims {
		if d, ok := declared[c.name]; ok {
			errs = append(errs, fmt.Errorf("%s: the generated %s %s has the name of %s: name one of them otherwise", c.owner(), c.kind, c.name, d))
		}
		if v, ok := first[c.name]; ok {
			errs = append(errs, fmt.Errorf("%s: the generated %s %s has the name of the %s generated for %s: name one of them otherwise", c.owner(), c.kind, c.name, v.kind, v.owner()))
			continue
		}
		first[c.name] = c
	}
	return errors.Join(errs...)
}

// owner is what the name is made from: the entity, and its index where the
// message is the reference by one.
func (c claim) owner() string {
	// What cannot be a member is refused where the reference is written.
	members, _ := refMembers(c.entity)
	for _, m := range members {
		if i, ok := m.(graph.Index); ok && nameMsg(c.entity, refByName(i)) == string(c.name) {
			return fmt.Sprintf("%s: index %q", c.entity.FullName(), i.Name())
		}
	}
	return string(c.entity.FullName())
}

// isWritten is whether the file is a contract this run writes. The plugin's
// `out` may be a directory below the module's root, which the plugin is not
// told, and the file is then read under a longer path than it is written.
func isWritten(path string, written []string) bool {
	for _, p := range written {
		if path == p || strings.HasSuffix(path, "/"+p) {
			return true
		}
	}
	return false
}

// declarations adds what the file declares in its package, each by its full
// name, with how an error calls it. A value of an enum is among them, since
// it is named beside its enum and not in it.
func declarations(f protoreflect.FileDescriptor, into map[protoreflect.FullName]string) {
	add := func(kind string, d protoreflect.Descriptor) {
		into[d.FullName()] = fmt.Sprintf("the %s declared in %s", kind, f.Path())
	}
	for i := range f.Messages().Len() {
		add("message", f.Messages().Get(i))
	}
	for i := range f.Services().Len() {
		add("service", f.Services().Get(i))
	}
	for i := range f.Extensions().Len() {
		add("extension", f.Extensions().Get(i))
	}
	for i := range f.Enums().Len() {
		e := f.Enums().Get(i)
		add("enum", e)
		for j := range e.Values().Len() {
			add("value of enum "+string(e.FullName()), e.Values().Get(j))
		}
	}
}
