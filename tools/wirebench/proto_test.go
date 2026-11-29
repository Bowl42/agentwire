package wirebench

import (
	"bytes"
	"context"
	"testing"

	"github.com/Bowl42/agentwire/validate"
	"github.com/Bowl42/agentwire/wireproto"
	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

// object compiles schema/agentwire.proto and returns its Object message.
func object(t *testing.T) protoreflect.MessageDescriptor {
	t.Helper()
	c := protocompile.Compiler{Resolver: &protocompile.SourceResolver{ImportPaths: []string{"../../schema"}}}
	files, err := c.Compile(context.Background(), "agentwire.proto")
	if err != nil {
		t.Fatal(err)
	}
	return files[0].Messages().ByName("Object")
}

// noUnknown reports a field protobuf could not place in the .proto, anywhere in m.
func noUnknown(m protoreflect.Message) bool {
	if len(m.GetUnknown()) > 0 {
		return false
	}
	ok := true
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsList() && fd.Message() != nil:
			for i := 0; i < v.List().Len() && ok; i++ {
				ok = noUnknown(v.List().Get(i).Message())
			}
		case fd.Message() != nil && !fd.IsMap():
			ok = noUnknown(v.Message())
		}
		return ok
	})
	return ok
}

// TestProtoDescribesTheEncoding checks the .proto against the encoding with protobuf's own runtime: every
// message of every benchmark log, and of the edge cases, parses as an Object with no field the .proto
// lacks, and marshals back, deterministically, to the same bytes; and wireproto decodes what protobuf
// marshals.
func TestProtoDescribesTheEncoding(t *testing.T) {
	desc := object(t)
	var msgs [][]byte
	for i := range data() {
		msgs = append(msgs, pbs[i]...)
	}
	for _, raw := range []string{
		`{"":1,"other_members":{"x_tool_call":[1.5,-0,1e400,123456789012345678901234567890]},"tool_call":null,"toolCall":true}`,
		`{"seq":"1","update":{"sessionUpdate":"agent_message","messageId":"n:m","content":[],"extra":{"c":{"f":{}}}}}`,
		`{"a":[false,0,"",{},[]],"b":-9223372036854775808}`,
	} {
		m, err := wireproto.FromJSON([]byte(raw), validate.Defaults())
		if err != nil {
			t.Fatal(err)
		}
		msgs = append(msgs, m)
	}
	for i, b := range msgs {
		m := dynamicpb.NewMessage(desc)
		if err := proto.Unmarshal(b, m); err != nil {
			t.Fatalf("message %d: protobuf refuses it: %v", i, err)
		}
		if !noUnknown(m) {
			t.Fatalf("message %d: fields the .proto does not describe", i)
		}
		again, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(again, b) {
			t.Fatalf("message %d: protobuf writes it differently", i)
		}
		if _, err := wireproto.Decode(again, validate.Defaults()); err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
	}
	if len(msgs) < 1000 {
		t.Fatalf("only %d messages", len(msgs))
	}
}
