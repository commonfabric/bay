package manifest

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// BenchmarkLoad_Copy reads the record in $BAY_TABS_COPY; see
// TestMoveTabs_Copy.
func BenchmarkLoad_Copy(b *testing.B) {
	root := os.Getenv("BAY_TABS_COPY")
	if root == "" {
		b.Skip("BAY_TABS_COPY names no folder of copies")
	}
	for _, name := range []string{"manifest.json", archiveName} {
		b.Run(name, func(b *testing.B) {
			var took []time.Duration
			for b.Loop() {
				start := time.Now()
				if _, err := Load(filepath.Join(root, "bay", name)); err != nil {
					b.Fatal(err)
				}
				took = append(took, time.Since(start))
			}
			slices.Sort(took)
			b.ReportMetric(float64(took[0].Microseconds()), "fastest-µs")
			b.ReportMetric(float64(took[len(took)/2].Microseconds()), "median-µs")
		})
	}
}
