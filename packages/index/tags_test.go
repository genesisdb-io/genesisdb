package index

import (
	"errors"
	"testing"

	"github.com/genesisdb-io/genesisdb/v2/packages/core"

	"github.com/genesisdb-io/genesisdb/v2/packages/core/layout"
)

func TestSmallestTagGroup(t *testing.T) {
	log := &memoryEventLog{format: layout.FormatCurrent}
	for position, tags := range []string{`["a"]`, `["a","z"]`} {
		event := newMemoryEvent("/a", "t", position)
		event.Tags = tags
		log.events = append(log.events, event)
	}
	index := New(t.TempDir(), log, Options{Format: log.format})
	if err := index.Open(); err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	snapshot, err := index.AcquireSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	first := index.smallestTagGroup(snapshot, [][]string{{"a"}, {"z"}})
	if first != 1 {
		t.Fatalf("first %d, want 1", first)
	}
	snapshot.files[index.paths.shard(categoryEventTags, core.TagShardNumber("z"))] += 100
	if _, err := index.HasEventWithAllTags(snapshot, []string{"a", "z"}); !errors.Is(err, core.ErrIndexCorrupt) {
		t.Fatalf("bad boundary: %v", err)
	}
	_, err = index.HasEventWithAllTags(snapshot, []string{"missing", "z"})
	if !errors.Is(err, core.ErrIndexCorrupt) {
		t.Fatalf("empty intersection hid corrupt shard: %v", err)
	}
}

func BenchmarkHasEventWithAllTags(b *testing.B) {
	log := &memoryEventLog{format: layout.FormatCurrent}
	for position := range 10000 {
		event := newMemoryEvent("/a", "t", position)
		event.Tags = `["a","b"]`
		if position == 9999 {
			event.Tags = `["a","b","c"]`
		}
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
