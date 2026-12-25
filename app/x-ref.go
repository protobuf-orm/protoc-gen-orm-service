package app

import (
	"errors"
	"fmt"
	"slices"

	"github.com/ettle/strcase"
	"github.com/protobuf-orm/protobuf-orm/graph"
	"github.com/protobuf-orm/protoc-gen-orm-service/internal/ast"
)

// refOneof is the name of the oneof that holds the reference's members.
const refOneof = "key"

// refMembers answers the members of the entity's reference, `<Entity>Ref`, in
// the order they are written: one for the key, one for each unique field, and
// one for each unique index that is not hidden. A hidden index is written to
// the schema but is not a way to name a row, so it has no member, and no
// message of its own either.
//
// That the members' numbers never meet is the graph's to refuse, as it builds
// the entity. What this refuses is what only this generator knows: a unique
// edge, which it does not write as a way to name a row.
func refMembers(entity graph.Entity) ([]graph.Elem, error) {
	vs := []graph.Elem{}
	for p := range entity.Keys() {
		switch p := p.(type) {
		case graph.Field:
		case graph.Edge:
			return nil, fmt.Errorf("%s.%s: the edge is unique, and this generator does not write an edge as a way to name a row in %sRef", entity.FullName(), p.Name(), entity.Name())
		case graph.Index:
			if p.IsHidden() {
				continue
			}
		default:
			panic(errUnknownPropType)
		}
		vs = append(vs, p)
	}

	slices.SortStableFunc(vs, func(a, b graph.Elem) int {
		return int(a.Number()) - int(b.Number())
	})
	return vs, nil
}

// refFor answers the members of the entity's reference, or why it cannot be
// written: what [refMembers] refuses, and a member whose name is one the
// reference already uses, since a member is named after its field or index.
// A field or an index may meet the oneof's own name; an index may also meet
// another member's (two fields of one name are protobuf's to refuse, and two
// indexes of one name the graph's).
//
// The names are read from what [fileWork.xMsgRef] writes, so a name it comes
// to write is refused without anybody remembering to add it here.
func refFor(entity graph.Entity) ([]graph.Elem, error) {
	members, err := refMembers(entity)
	if err != nil {
		return nil, err
	}

	names := map[string]int{refOneof: 1}
	for _, m := range members {
		names[m.Name()]++
	}
	errs := []error{}
	for _, m := range members {
		if names[m.Name()] < 2 {
			continue
		}

		kind := "index"
		if _, ok := m.(graph.Index); !ok {
			if m.Name() != refOneof {
				// Met by an index, which is the one named for it.
				continue
			}
			kind = "field"
		}
		what := "a member of"
		if m.Name() == refOneof {
			what = "the oneof of"
		}
		errs = append(errs, fmt.Errorf("%s: %s %q is named as %s %sRef already is: name the %s otherwise", entity.FullName(), kind, m.Name(), what, entity.Name(), kind))
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	return members, nil
}

// xMsgRef writes the entity's reference, or, where it cannot be written (see
// [refFor]), says why on the work, which [App.Run] answers as its error. It is
// refused there and not before because a reference is written only where
// something asks for it: an entity that is asked nothing of is left as it
// was.
func (w *fileWork) xMsgRef() ast.Message {
	return w.defineMsg("Ref", func(m *ast.Message) {
		members, err := refFor(w.entity)
		if err != nil {
			w.root.errs = append(w.root.errs, err)
			return
		}

		u := make([]ast.MessageOneofBody, 0, len(members))
		for _, p := range members {
			f := ast.MessageOneofField{
				Name:   p.Name(),
				Number: int(p.Number()),
			}

			switch p := p.(type) {
			case graph.Field:
				f.Type = w.useFieldType(p)
				f.Opts = w.fieldTypeOptions(p)

			case graph.Index:
				f.Type = w.xMsgRefByIndex(p).Name

			default:
				panic(errUnknownPropType)
			}
			u = append(u, f)
		}

		m.Body = append(m.Body, ast.MessageOneof{
			Name: refOneof,
			Body: u,
		})
	})
}

// refByName is the name of the reference by the index, less the entity's.
func refByName(index graph.Index) string {
	return "RefBy" + strcase.ToPascal(index.Name())
}

func (w *fileWork) xMsgRefByIndex(index graph.Index) ast.Message {
	return w.defineMsg(refByName(index), func(m *ast.Message) {
		for p := range index.Props() {
			f := ast.MessageField{
				Name:   p.Name(),
				Number: int(p.Number()),
			}

			switch u := p.(type) {
			case graph.Field:
				f.Type = w.useFieldType(u)
				f.Opts = w.fieldTypeOptions(u)

			case graph.Edge:
				f.Type = w.withEntity(u.Target()).xMsgRef().Name

			default:
				panic(errUnknownPropType)
			}
			m.Body = append(m.Body, f)
		}
	})
}
