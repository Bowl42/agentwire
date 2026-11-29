package fold_test

import (
	"sync"
	"testing"

	"github.com/Bowl42/agentwire/fold"
	"github.com/Bowl42/agentwire/internal/benchlogs"
	"github.com/Bowl42/agentwire/validate"
)

var (
	benchOnce sync.Once
	benchSets []benchlogs.Dataset
)

// BenchmarkFold folds realistic logs end to end, so regressions in the reducer's cost show: the four
// captured fixtures scaled up, a large-text log and a log of many small chunks (internal/benchlogs).
// Throughput is in bytes of the logs' JSON.
func BenchmarkFold(b *testing.B) {
	benchOnce.Do(func() { benchSets = benchlogs.Datasets() })
	lim := validate.Defaults()
	for _, d := range benchSets {
		log := d.Log()
		size := int64(0)
		for _, e := range d.Entries {
			size += int64(len(e)) + 1
		}
		b.Run(d.Name, func(b *testing.B) {
			b.SetBytes(size)
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := fold.Fold(log, lim); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
