package workerv1

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// TestGoldenVectors pins the bytes of every message: testdata/vectors.json
// holds each as JSON and as its encoding, and another implementation must
// read and write the same.
func TestGoldenVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Message string          `json:"message"`
		JSON    json.RawMessage `json:"json"`
		Hex     string          `json:"hex"`
	}
	if err = json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	seen := map[protoreflect.Name]bool{}
	pkg := File_worker_proto.Package()
	for _, v := range vectors {
		mt, err := protoregistry.GlobalTypes.FindMessageByName(pkg.Append(protoreflect.Name(v.Message)))
		if err != nil {
			t.Errorf("%s: %v", v.Message, err)
			continue
		}
		seen[protoreflect.Name(v.Message)] = true
		fromJSON := mt.New().Interface()
		if err = protojson.Unmarshal(v.JSON, fromJSON); err != nil {
			t.Errorf("%s: read its JSON: %v", v.Message, err)
			continue
		}
		encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(fromJSON)
		if err != nil {
			t.Errorf("%s: %v", v.Message, err)
			continue
		}
		if got := hex.EncodeToString(encoded); got != v.Hex {
			t.Errorf("%s encodes to\n%s\nand the vector says\n%s", v.Message, got, v.Hex)
			continue
		}
		fromBytes := mt.New().Interface()
		if err = proto.Unmarshal(encoded, fromBytes); err != nil || !proto.Equal(fromBytes, fromJSON) {
			t.Errorf("%s: its bytes read back as %v, %v", v.Message, fromBytes, err)
		}
	}
	messages := File_worker_proto.Messages()
	for i := range messages.Len() {
		if name := messages.Get(i).Name(); !seen[name] {
			t.Errorf("message %s has no vector", name)
		}
	}
}
