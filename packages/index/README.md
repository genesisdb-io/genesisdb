# github.com/genesisdb-io/genesisdb/v2/packages/index

Fixed-shard file indexes over any append-only event log that implements `core.EventLogReader`. At most 1538 index files, atomic batch publication through a state journal, crash recovery and migration of older layouts. Depends on `core` only.

```sh
go get github.com/genesisdb-io/genesisdb/v2/packages/index
```

```go
idx := index.New("data", eventLogReader, index.Options{})
err := idx.Open()
err = idx.Publish(appendedEvents, logSize)
snapshot, err := idx.AcquireSnapshot()
set := index.NewPostingSet()
err = idx.Select(snapshot, core.EventSelector{EventTypes: []string{"registered"}}, set)
```

Tag intersections scan each shard once per group. They start with the group covering the fewest published shard bytes and retain only its matching locations as candidates. Unrelated tokens sharing a shard can skew this estimate.

Shard scans are linear in shard size. The fixed file count is not a constant-time lookup guarantee. Use `snapshot.WithContext(ctx)` and `NewPostingSetContext(ctx)` for cancellation and selection budgets. See [docs/storage-format.md](../../docs/storage-format.md).
