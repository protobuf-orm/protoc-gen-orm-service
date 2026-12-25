package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/protobuf-orm/protobuf-orm/graph"
	"github.com/protobuf-orm/protobuf-orm/ormpb"
	"github.com/protobuf-orm/protoc-gen-orm-service/internal/ast"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	_ "google.golang.org/protobuf/types/known/timestamppb"
)

// Members is what a message the contract writes for an entity has of its own,
// beside the entity's props: `ref` in `<Entity>PatchRequest`, `all` in
// `<Entity>Select`, a nullable prop's `<prop>_null`. A prop named as one of
// them is a second field of one name in that message, and the contract does
// not compile. It is refused ([refuseMembers]), and not renamed: the contract
// is every client's wire, and a member renamed for one app is a contract its
// clients cannot read by the schema's name.
type Members struct {
	// Message is the message's name less the entity's, "PatchRequest".
	Message string
	// Names are the members the message has whatever the entity is.
	Names []string
	// Forms are the members it has for some props, each the prop's name and
	// a suffix: "_null" is `<prop>_null`.
	Forms []string
}

// ContractMembers are the [Members] of every message the contract writes for
// an entity with the entity's props in it, in the order they are written.
//
// They are read from what this generator writes rather than listed by hand:
// the contract is written for a probe entity, with every verb, and a field of
// one of its messages that is not named after a prop of the probe is the
// message's own -- a name of its own if it is named after none, a form if it
// is a prop's name and a suffix. A member a message comes to have is in the
// set the day it is written, without a list somewhere having to be told.
//
// A message with none of the probe's props in it (GetRequest, ApplyRequest,
// AddManyRequest, ...) has nothing to meet and is not among them; nor is the
// reference, whose members sit in its oneof and are [refFor]'s.
func ContractMembers() []Members { return readMembers().set }

type members struct {
	set []Members
	err error
}

var (
	membersOnce sync.Once
	theMembers  members
)

func readMembers() members {
	membersOnce.Do(func() { theMembers = probeMembers() })
	return theMembers
}

// The probe has a prop of each kind a message makes a member for: the key, a
// plain field (whose presence is explicit, which makes it nullable too), a
// nullable one and the version. No prop's name begins another's,
// so a form is read off one prop only.
const (
	probePackage = "orm_service_members"
	probeName    = "OrmServiceMembersProbe"
)

func probeFile() *descriptorpb.FileDescriptorProto {
	field := func(name string, number int32, t descriptorpb.FieldDescriptorProto_Type, typeName string, opts *ormpb.FieldOptions) *descriptorpb.FieldDescriptorProto {
		o := &descriptorpb.FieldOptions{}
		proto.SetExtension(o, ormpb.E_Field, opts)
		f := &descriptorpb.FieldDescriptorProto{
			Name:     proto.String(name),
			Number:   proto.Int32(number),
			Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:     t.Enum(),
			JsonName: proto.String(name),
			Options:  o,
		}
		if typeName != "" {
			f.TypeName = proto.String(typeName)
		}
		return f
	}
	str := descriptorpb.FieldDescriptorProto_TYPE_STRING

	o := &descriptorpb.MessageOptions{}
	proto.SetExtension(o, ormpb.E_Message, &ormpb.MessageOptions{})
	return &descriptorpb.FileDescriptorProto{
		Name:       proto.String(probePackage + "/probe.proto"),
		Package:    proto.String(probePackage),
		Dependency: []string{"orm.proto", "google/protobuf/timestamp.proto"},
		Syntax:     proto.String("editions"),
		Edition:    descriptorpb.Edition_EDITION_2023.Enum(),
		MessageType: []*descriptorpb.DescriptorProto{{
			Name: proto.String(probeName),
			Field: []*descriptorpb.FieldDescriptorProto{
				field("id", 1, str, "", ormpb.FieldOptions_builder{Key: proto.Bool(true)}.Build()),
				field("plain", 2, str, "", &ormpb.FieldOptions{}),
				field("nullable", 3, str, "", ormpb.FieldOptions_builder{Nullable: proto.Bool(true)}.Build()),
				field("version", 4, descriptorpb.FieldDescriptorProto_TYPE_MESSAGE, ".google.protobuf.Timestamp",
					ormpb.FieldOptions_builder{Version: &ormpb.VersionOptions{}}.Build()),
			},
			Options: o,
		}},
	}
}

func probeMembers() members {
	fd, err := protodesc.NewFile(probeFile(), protoregistry.GlobalFiles)
	if err != nil {
		return members{err: fmt.Errorf("members of the contract: the probe: %w", err)}
	}
	g := graph.NewGraph()
	if err := graph.Parse(context.Background(), g, fd); err != nil {
		return members{err: fmt.Errorf("members of the contract: the probe: %w", err)}
	}
	probe, ok := g.Entities[fd.Messages().Get(0).FullName()]
	if !ok {
		return members{err: errors.New("members of the contract: the probe is not an entity")}
	}

	props := []string{}
	for p := range probe.Props() {
		props = append(props, p.Name())
	}

	set := []Members{}
	for _, m := range writeEveryVerb(probe) {
		names := fieldNames(m)
		if !slices.ContainsFunc(names, func(n string) bool { return slices.Contains(props, n) }) {
			continue
		}

		v := Members{Message: strings.TrimPrefix(m.Name, nameMsg(probe, ""))}
		for _, n := range names {
			if slices.Contains(props, n) {
				continue
			}
			form := ""
			for _, p := range props {
				if s, ok := strings.CutPrefix(n, p); ok && strings.HasPrefix(s, "_") {
					form = s
				}
			}
			if form != "" {
				if !slices.Contains(v.Forms, form) {
					v.Forms = append(v.Forms, form)
				}
			} else {
				v.Names = append(v.Names, n)
			}
		}
		set = append(set, v)
	}
	return members{set: set}
}

// fieldNames are the names of the message's fields, as written; a field of a
// oneof is not among them, and neither is the oneof.
func fieldNames(m ast.Message) []string {
	vs := []string{}
	for _, b := range m.Body {
		if f, ok := b.(ast.MessageField); ok {
			vs = append(vs, f.Name)
		}
	}
	return vs
}

// writeEveryVerb writes the contract for the entity as [work.run] does, as
// though it asked for every verb, and answers the messages written for it, in
// the order they are. It is written apart from the contract being generated,
// and what it cannot write is not said here: the contract's own run says it,
// where the entity asks for it.
func writeEveryVerb(entity graph.Entity) []ast.Message {
	// Where a contract is does not matter to what is in this one.
	w := newWork(func(src string) (string, error) { return src, nil })

	f := &ast.File{}
	_ = w.run(context.Background(), f, everyVerb{entity})

	vs := []ast.Message{}
	for _, d := range f.Defs {
		if m, ok := d.(ast.Message); ok {
			vs = append(vs, m)
		}
	}
	return vs
}

// everyVerb is the entity asking for every verb, so that a prop is refused
// from the first day and not the day a verb is asked for.
type everyVerb struct{ graph.Entity }

func (e everyVerb) Rpcs() graph.RpcMap { return everyRpc{e.Entity.Rpcs()} }

type everyRpc struct{ graph.RpcMap }

func (everyRpc) HasAdd() bool     { return true }
func (everyRpc) HasAddMany() bool { return true }
func (everyRpc) HasGet() bool     { return true }
func (everyRpc) HasPatch() bool   { return true }
func (everyRpc) HasApply() bool   { return true }
func (everyRpc) HasErase() bool   { return true }

func (m everyRpc) GetAddMany() graph.RpcAddMany {
	if m.RpcMap.HasAddMany() {
		return m.RpcMap.GetAddMany()
	}
	return anyAddMany{}
}

type anyAddMany struct{ graph.RpcAddMany }

func (anyAddMany) Max() int { return graph.DefaultAddManyMax }

// refuseMembers answers every prop of the entity named as a member a message
// of its contract has already ([ContractMembers]), or nil. The contract is
// written for the entity with every verb, so a prop is refused whatever verbs
// the entity asks for today, and only where it is written beside the member:
// the key is never in a PatchRequest and is `all` in a Select, so a key named
// `ref` or `all` meets nothing.
func refuseMembers(entity graph.Entity) error {
	s := readMembers()
	if s.err != nil {
		return s.err
	}
	checked := map[string]bool{}
	for _, v := range s.set {
		if len(v.Names) > 0 || len(v.Forms) > 0 {
			checked[v.Message] = true
		}
	}

	errs := []error{}
	for _, m := range writeEveryVerb(entity) {
		message := strings.TrimPrefix(m.Name, nameMsg(entity, ""))
		if !checked[message] {
			continue
		}

		seen := map[string]int{}
		names := fieldNames(m)
		for _, n := range names {
			seen[n]++
		}
		for p := range entity.Props() {
			if seen[p.Name()] < 2 {
				continue
			}
			errs = append(errs, fmt.Errorf("%s.%s: the generated %s has a member named %s already; name the field otherwise",
				entity.FullName(), p.Name(), entity.Name()+message, p.Name()))
		}
	}
	return errors.Join(errs...)
}
