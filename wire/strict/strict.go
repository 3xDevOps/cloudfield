// Package strict finds the fields of a message its reader does not know,
// so a request that carries one is refused, not half obeyed.
package strict

import (
	"fmt"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Check returns an error naming the first message in m, m included, that
// carries a field this build does not know, or an enum value it has no
// name for.
func Check(m proto.Message) error {
	return check(m.ProtoReflect())
}

func check(m protoreflect.Message) error {
	name := m.Descriptor().FullName()
	if len(m.GetUnknown()) > 0 {
		return fmt.Errorf("%s carries a field this side does not know", name)
	}
	var err error
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsMap():
			v.Map().Range(func(_ protoreflect.MapKey, item protoreflect.Value) bool {
				err = value(name, fd.MapValue(), item)
				return err == nil
			})
		case fd.IsList():
			for i := 0; i < v.List().Len() && err == nil; i++ {
				err = value(name, fd, v.List().Get(i))
			}
		default:
			err = value(name, fd, v)
		}
		return err == nil
	})
	return err
}

func value(in protoreflect.FullName, fd protoreflect.FieldDescriptor, v protoreflect.Value) error {
	switch fd.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return check(v.Message())
	case protoreflect.EnumKind:
		if fd.Enum().Values().ByNumber(v.Enum()) == nil {
			return fmt.Errorf("%s.%s is %d, a value this side does not know", in, fd.Name(), v.Enum())
		}
	}
	return nil
}
