package strict_test

import (
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/wire/strict"
	workerv1 "github.com/cloudfield-ai/cloudfield/wire/worker/v1"
)

func unknown() []byte {
	return protowire.AppendVarint(protowire.AppendTag(nil, 15000, protowire.VarintType), 1)
}

func TestCheck(t *testing.T) {
	whole := func() *workerv1.ListReply {
		return &workerv1.ListReply{Vms: []*workerv1.VM{{VmId: "a", Kind: workerv1.Kind_KIND_BARE}, {VmId: "b"}}}
	}
	if err := strict.Check(whole()); err != nil {
		t.Fatalf("a message of known fields is refused: %v", err)
	}
	top := whole()
	top.ProtoReflect().SetUnknown(unknown())
	nested := whole()
	nested.Vms[1].ProtoReflect().SetUnknown(unknown())
	enum := whole()
	enum.Vms[0].Kind = 9999
	for name, m := range map[string]proto.Message{"an unknown field": top, "an unknown field in a listed message": nested, "an unknown enum value": enum} {
		if strict.Check(m) == nil {
			t.Errorf("a message with %s is accepted", name)
		}
	}
	// The refusal must hold for bytes off the wire, where the field arrives.
	encoded, err := proto.Marshal(nested)
	if err != nil {
		t.Fatal(err)
	}
	read := &workerv1.ListReply{}
	if err = proto.Unmarshal(encoded, read); err != nil {
		t.Fatal(err)
	}
	if strict.Check(read) == nil {
		t.Error("a decoded message with an unknown field is accepted")
	}
}
