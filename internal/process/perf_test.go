package process

import (
	"os"
	"strconv"
	"testing"
	"time"
)

// BenchmarkStoreIDs measures the allocation cost paid even when a page
// loads no records. IDs reads only names, so empty directories suffice.
func BenchmarkStoreIDs(b *testing.B) {
	for _, size := range []int{1000, 5000, 40000} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			store := NewStore(b.TempDir())
			var generator IDs
			for range size {
				if err := os.Mkdir(string(store.Dir(generator.Next(time.Now()))), 0700); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				ids, err := store.IDs()
				if err != nil || len(ids) != size {
					b.Fatalf("found %d of %d directories: %v", len(ids), size, err)
				}
			}
		})
	}
}
