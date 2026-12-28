package helperv1

import (
	"encoding/hex"
	"errors"
	"testing"

	spb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

// The bytes of each message, as the helper written before this module
// sends and reads them.
func TestVectors(t *testing.T) {
	for _, v := range []struct {
		message proto.Message
		hex     string
	}{
		{&SpawnRequest{Process: &Process{Id: "p1", Argv: []string{"/bin/sh", "-c", "echo hi"}, Env: []string{"A=b"}, User: "1000:1000", Dir: "/tmp", Lossless: true, NoNewPrivileges: true}},
			"0a340a02703112072f62696e2f736812022d6312076563686f2068691a03413d622209313030303a313030302a042f746d7038014001"},
		{&SpawnReply{}, ""},
		{&SpawnFailure{ExitCode: 127}, "087f"},
		{&ReadRequest{Id: "p1", Stream: Stream_STREAM_STDERR, Offset: 300, MaxBytes: 65536}, "0a027031100218ac0220808004"},
		{&ReadReply{Offset: 300, Data: []byte("hi\n"), Eof: true}, "08ac02120368690a1801"},
		{&WriteRequest{Id: "p1", Data: []byte("in"), Close: true}, "0a0270311202696e1801"},
		{&WriteReply{Written: 2}, "0802"},
		{&SignalRequest{Id: "p1", Signal: 15}, "0a027031100f"},
		{&SignalReply{}, ""},
		{&StatusRequest{Id: "p1", Wait: true}, "0a0270311001"},
		{&StatusReply{Exited: true, ExitCode: 143}, "0801108f01"},
	} {
		name := v.message.ProtoReflect().Descriptor().Name()
		got, err := proto.MarshalOptions{Deterministic: true}.Marshal(v.message)
		if err != nil {
			t.Fatal(err)
		}
		if hex.EncodeToString(got) != v.hex {
			t.Errorf("%s encodes to\n%x\nand the vector says\n%s", name, got, v.hex)
			continue
		}
		back := v.message.ProtoReflect().New().Interface()
		if err = proto.Unmarshal(got, back); err != nil || !proto.Equal(back, v.message) {
			t.Errorf("%s: its bytes read back as %v, %v", name, back, err)
		}
	}
}

// A failed start is told from any other error by the detail the helper
// attaches, under the type name it has always used.
func TestStartFailure(t *testing.T) {
	failed := status.FromProto(&spb.Status{
		Code: int32(codes.NotFound), Message: "no such program",
		Details: []*anypb.Any{{TypeUrl: "type.googleapis.com/cloudfield.guest.v1.SpawnFailure", Value: []byte{0x08, 0x7f}}},
	}).Err()
	if failure, ok := StartFailure(failed); !ok || failure.GetExitCode() != 127 {
		t.Errorf("StartFailure = %v, %t", failure, ok)
	}
	for _, err := range []error{nil, errors.New("plain"), status.Error(codes.NotFound, "no such process"),
		status.FromProto(&spb.Status{Code: int32(codes.NotFound), Details: []*anypb.Any{{TypeUrl: "type.googleapis.com/other.Message", Value: []byte{0x08, 0x7f}}}}).Err(),
	} {
		if failure, ok := StartFailure(err); ok {
			t.Errorf("StartFailure(%v) = %v", err, failure)
		}
	}
}
