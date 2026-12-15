package index

import (
	"testing"

	"github.com/genesisdb-io/genesisdb/v2/packages/core/layout"
)

func BenchmarkHasEventWithAllTags(b *testing.B) {
	log := &memoryEventLog{format: layout.FormatCurrent}
	for position := range 10000 {
		event := newMemoryEvent("/a", "t", position)
		event.Tags = `["a","b","c"]`
		log.events = append(log.events, event)
	}
	index := New(b.TempDir(), log, Options{Format: log.format})
	if err := index.Open(); err != nil {
		b.Fatal(err)
	}
	defer index.Close()
	snapshot, err := index.AcquireSnapshot()
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		found, err := index.HasEventWithAllTags(snapshot, []string{"a", "b", "c"})
		if err != nil || !found {
			b.Fatalf("found %v, error %v", found, err)
		}
	}
}
