package wirebench

import (
	"github.com/Bowl42/agentwire/internal/benchlogs"
	"github.com/Bowl42/agentwire/internal/native"
	"github.com/Bowl42/agentwire/wireproto"
)

// Dataset is one benchmark log (internal/benchlogs).
type Dataset = benchlogs.Dataset

// Datasets builds the benchmark logs, from the repository two levels up.
func Datasets() []Dataset {
	benchlogs.Root = "../../"
	return benchlogs.Datasets()
}

// ProtoBytes is a dataset's protobuf stream: header first, each message preceded by its length.
func ProtoBytes(d Dataset) []byte {
	h, _ := native.Decode(d.Header)
	m, err := wireproto.Encode(h.(map[string]any))
	if err != nil {
		panic(err)
	}
	b := wireproto.AppendFrame(nil, m)
	for _, v := range d.Values {
		m, err := wireproto.Encode(v)
		if err != nil {
			panic(err)
		}
		b = wireproto.AppendFrame(b, m)
	}
	return b
}
