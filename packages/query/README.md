# github.com/genesisdb-io/genesisdb/v2/packages/query

The engine of the GenesisDB Query Language (GDBQL): parser, index planner and executor over any `core.EventSource`. Depends on `core` only.

```sh
go get github.com/genesisdb-io/genesisdb/v2/packages/query
```

```go
result, err := query.Run(ctx, source, "STREAM e FROM events WHERE e.subject UNDER '/user' MAP { id: e.id }")
```

Event metadata `e.tags` is valid only in `WHERE` with `e.tags CONTAINS 'a'`. Combine predicates with `AND`, `OR` and parentheses. Use `e.data.tags` to project a payload field. In a subquery, `MAP { * }` preserves event tags. A projected field named `tags` supports ordinary field comparisons in the outer query.

See [docs/gdbql.md](../../docs/gdbql.md).
