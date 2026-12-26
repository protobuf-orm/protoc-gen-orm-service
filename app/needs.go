package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/protobuf-orm/protobuf-orm/graph"
	"github.com/protobuf-orm/protoc-gen-orm-service/internal/ast"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// need is a message of an edge's target that the contract with the edge names,
// and that the target's contract therefore has to have.
type need struct {
	edge graph.Edge
	// msg is the message's name less the target's, "Ref".
	msg string
	// verbs are the ones that make the target write it, as an error says them.
	verbs string
	// write writes it, for the target.
	write func(target *fileWork) ast.Message
}

// refOf references the `<Entity>Ref` of the entity the edge points at.
func (w *fileWork) refOf(e graph.Edge) string {
	return w.need(need{e, "Ref", "get, patch, apply or erase", (*fileWork).xMsgRef})
}

// selectOf references the `<Entity>Select` of the entity the edge points at.
func (w *fileWork) selectOf(e graph.Edge) string {
	return w.need(need{e, "Select", "get", (*fileWork).xMsgSelect})
}

// need records that the contract names the message, and answers its name. What
// is written here is written on a fileWork that is dropped: whether the
// target's contract has the message is for [work.fill] and [work.refuseNeeds]
// to see to, once everything the verbs ask for is known.
func (w *fileWork) need(n need) string {
	w.needs = append(w.needs, n)
	return n.write(w.withEntity(n.edge)).Name
}

func (w *fileWork) has(n need) bool {
	_, ok := w.msgs[nameMsg(w.entity, n.msg)]
	return ok
}

// contract is what is written for one schema file: a fileWork for each of its
// entities, in the order they are declared. An entity that was refused is not
// among them.
type contract []*fileWork

func (c contract) find(entity graph.Entity) *fileWork {
	for _, fw := range c {
		if fw.entity.FullName() == entity.FullName() {
			return fw
		}
	}
	return nil
}

// fill writes the messages that the edges declared in the file need of the
// entities of the same file, an entity's edges to itself among them. A message
// written so may need another, as a reference by an index over an edge does,
// so it goes on until nothing is missing. They come after what the entity's
// own verbs write.
//
// Edges of other files are not looked at, though a run may have some at hand:
// the run that writes this file does not have to be one that sees them, and
// under buf's default strategy, a run for each directory, it often is not. A
// message written because of them would come and go with the invocation. See
// [work.refuseNeeds].
func (c contract) fill() {
	for again := true; again; {
		again = false
		for _, fw := range c {
			for ; fw.filled < len(fw.needs); fw.filled++ {
				again = true
				n := fw.needs[fw.filled]
				t := c.find(n.edge.Target())
				if t == nil || t.has(n) || c.sees(n) {
					continue
				}
				n.write(t)
			}
		}
	}
}

// sees is whether the message needed is one that a schema file declares by
// hand, where the contract finds it: in a file it imports, or one that such a
// file imports publicly. It is then not the target's to write; an entity whose
// `<Entity>Ref` was never written could be pointed at by declaring one, and a
// second would not compile beside it.
//
// The contracts imported for the edges' targets are not looked at. One that is
// among the inputs is of an earlier run, and this one may be about to write it
// without the message.
func (c contract) sees(n need) bool {
	name := protoreflect.FullName(nameMsg(n.edge.Target(), n.msg))

	files := map[string]protoreflect.FileDescriptor{}
	var collect func(fd protoreflect.FileDescriptor)
	collect = func(fd protoreflect.FileDescriptor) {
		if _, ok := files[fd.Path()]; ok {
			return
		}
		files[fd.Path()] = fd
		for i := range fd.Imports().Len() {
			collect(fd.Imports().Get(i).FileDescriptor)
		}
	}
	collect(c[0].entity.Descriptor().ParentFile())

	var declares func(fd protoreflect.FileDescriptor) bool
	declares = func(fd protoreflect.FileDescriptor) bool {
		if fd.Package() == name.Parent() && (fd.Messages().ByName(name.Name()) != nil || fd.Enums().ByName(name.Name()) != nil) {
			return true
		}
		for i := range fd.Imports().Len() {
			if v := fd.Imports().Get(i); v.IsPublic && declares(v.FileDescriptor) {
				return true
			}
		}
		return false
	}
	for _, fw := range c {
		for name, path := range fw.imports {
			if strings.HasPrefix(name, targetImport) {
				continue
			}
			if fd, ok := files[path]; ok && declares(fd) {
				return true
			}
		}
	}
	return false
}

// refuseNeeds says on the work every edge that needs a message the target's
// contract does not have, as [App.Run] answers for its error: the contract
// would name what is written nowhere, and not compile. What the edges of the
// target's own file need is there by now ([contract.fill]), so what is left is
// an edge from another file, and it is the target that has to ask.
func (w *work) refuseNeeds(ctx context.Context, c contract) {
	for _, fw := range c {
		for _, n := range fw.needs {
			target := n.edge.Target()
			// The graph refuses such an entity as it is parsed, so no schema
			// comes here with one. It is still asked, since the graph is handed
			// to [App.Run] by its caller, and [work.targetHas] takes a target it
			// does not find for one that is refused already: this one would be
			// named and written nowhere.
			if _, ok := target.Descriptor().Parent().(protoreflect.FileDescriptor); !ok {
				w.errs = append(w.errs, fmt.Errorf("%s: %s, which the edge points at, is declared inside another message, and no contract is written for one that is: declare it at the top of its file", n.edge.FullName(), target.FullName()))
				continue
			}

			ok, err := w.targetHas(ctx, n)
			if err != nil {
				w.errs = append(w.errs, fmt.Errorf("%s: the contract of %s, which the edge points at: %w", n.edge.FullName(), target.FullName(), err))
				continue
			}
			if ok || c.sees(n) {
				continue
			}
			w.errs = append(w.errs, fmt.Errorf("%s: the contract would name %s, which the contract of %s does not have: ask for %s in %s",
				n.edge.FullName(), nameMsg(target, n.msg), target.FullName(), n.verbs, target.FullName()))
		}
	}
}

// targetHas is whether the contract of the edge's target has the message, by
// the same rule whether this run writes that contract or another does. A
// target that is refused is taken to have it: that it is refused is said
// already, or is said by the run that writes it.
func (w *work) targetHas(ctx context.Context, n need) (bool, error) {
	target := n.edge.Target()
	c, ok := w.contracts[target.Path()]
	if !ok {
		// Most targets ask for it themselves, and then the rest of the file has
		// no say in it.
		fw, err := newWork(w.contractPath).ask(target)
		if err != nil || fw.has(n) {
			return true, nil
		}

		c, err = w.contractElsewhere(ctx, target.Descriptor().ParentFile())
		if err != nil {
			return false, err
		}
		w.contracts[target.Path()] = c
	}

	fw := c.find(target)
	return fw == nil || fw.has(n), nil
}

// contractElsewhere is the contract another run writes for the file. The file
// is parsed on its own, since the graph of this run has of it only what this
// run's edges point at, and not the entities beside them whose edges have a
// say in what is written.
func (w *work) contractElsewhere(ctx context.Context, src protoreflect.FileDescriptor) (contract, error) {
	g := graph.NewGraph()
	if err := graph.Parse(ctx, g, src); err != nil {
		return nil, fmt.Errorf("parse entities: %s: %w", src.Path(), err)
	}

	o := newWork(w.contractPath)
	c := contract{}
	for i := range src.Messages().Len() {
		entity, ok := g.Entities[src.Messages().Get(i).FullName()]
		if !ok {
			continue
		}
		if fw, err := o.ask(entity); err == nil {
			c = append(c, fw)
		}
	}
	c.fill()
	return c, nil
}
