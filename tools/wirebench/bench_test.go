package wirebench

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/Bowl42/agentwire/fold"
	"github.com/Bowl42/agentwire/internal/native"
	"github.com/Bowl42/agentwire/validate"
	"github.com/Bowl42/agentwire/wireproto"
	"github.com/klauspost/compress/zstd"
)

var (
	once sync.Once
	sets []Dataset
	pbs  [][][]byte // each dataset's entries in protobuf form
)

func data() []Dataset {
	once.Do(func() {
		sets = Datasets()
		for _, d := range sets {
			var es [][]byte
			for _, v := range d.Values {
				m, err := wireproto.Encode(v)
				if err != nil {
					panic(err)
				}
				es = append(es, m)
			}
			pbs = append(pbs, es)
		}
	})
	return sets
}

func jsonSize(d Dataset) int64 {
	n := 0
	for _, e := range d.Entries {
		n += len(e) + 1
	}
	return int64(n)
}

// The mapping is lossless: every entry comes back as the same JSON value.
func TestRoundTrip(t *testing.T) {
	for i, d := range data() {
		for j, v := range d.Values {
			back, err := wireproto.Decode(pbs[i][j], validate.Defaults())
			if err != nil {
				t.Fatalf("%s entry %d: %v", d.Name, j, err)
			}
			if string(native.Encode(back)) != string(native.Encode(v)) {
				t.Fatalf("%s entry %d:\n got %s\nwant %s", d.Name, j, native.Encode(back), native.Encode(v))
			}
		}
	}
}

func gz(b []byte) int {
	var buf bytes.Buffer
	w, _ := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
	w.Write(b)
	w.Close()
	return buf.Len()
}

func zs(b []byte) int {
	w, _ := zstd.NewWriter(nil)
	defer w.Close()
	return len(w.EncodeAll(b, nil))
}

// TestWireSizes prints each dataset's size on the wire, raw and compressed, in both forms.
func TestWireSizes(t *testing.T) {
	fmt.Printf("| dataset | entries | JSON | proto | proto/JSON | JSON gzip | proto gzip | JSON zstd | proto zstd |\n")
	fmt.Printf("|---|---|---|---|---|---|---|---|---|\n")
	for _, d := range data() {
		j, p := d.JSONBytes(), ProtoBytes(d)
		fmt.Printf("| %s | %d | %d | %d | %.2f | %d | %d | %d | %d |\n", d.Name, len(d.Entries), len(j), len(p),
			float64(len(p))/float64(len(j)), gz(j), gz(p), zs(j), zs(p))
	}
}

func BenchmarkEncode(b *testing.B) {
	for _, d := range data() {
		b.Run("json/"+d.Name, func(b *testing.B) {
			b.SetBytes(jsonSize(d))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				for _, v := range d.Values {
					_ = native.Encode(v)
				}
			}
		})
		b.Run("proto/"+d.Name, func(b *testing.B) {
			b.SetBytes(jsonSize(d)) // the same content, so MB/s compare directly
			b.ReportAllocs()
			var buf []byte
			for i := 0; i < b.N; i++ {
				for _, v := range d.Values {
					var err error
					if buf, err = wireproto.Append(buf[:0], v); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}

func BenchmarkDecode(b *testing.B) {
	lim := validate.Defaults()
	for k, d := range data() {
		b.Run("json/"+d.Name, func(b *testing.B) {
			b.SetBytes(jsonSize(d))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				for _, e := range d.Entries {
					if _, err := native.Decode(e); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
		b.Run("proto/"+d.Name, func(b *testing.B) {
			b.SetBytes(jsonSize(d))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				for _, e := range pbs[k] {
					if _, err := wireproto.Decode(e, lim); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}

// BenchmarkFold is end to end: from the wire form to the folded state and projection. The reducer reads
// JSON, so the protobuf path converts each message to its JSON line first (wireproto.ToJSON), as a
// reader of the protobuf wire does.
func BenchmarkFold(b *testing.B) {
	lim := validate.Defaults()
	for k, d := range data() {
		log := append([]json.RawMessage{d.Header}, d.Entries...)
		b.Run("json/"+d.Name, func(b *testing.B) {
			b.SetBytes(jsonSize(d))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := fold.Fold(log, lim); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("proto/"+d.Name, func(b *testing.B) {
			b.SetBytes(jsonSize(d))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				l := make([]json.RawMessage, 0, len(pbs[k])+1)
				l = append(l, d.Header)
				for _, e := range pbs[k] {
					j, err := wireproto.ToJSON(e, lim)
					if err != nil {
						b.Fatal(err)
					}
					l = append(l, j)
				}
				if _, err := fold.Fold(l, lim); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
