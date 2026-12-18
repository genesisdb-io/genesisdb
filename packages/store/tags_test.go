package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/genesisdb-io/genesisdb/v2/packages/core"
	"github.com/genesisdb-io/genesisdb/v2/packages/core/fsutil"
	"github.com/genesisdb-io/genesisdb/v2/packages/core/layout"
)

func newTaggedEvent(subject, eventType, tags string) *core.Event {
	event := newTestEvent(subject, eventType, map[string]any{"subject": subject})
	event.Tags = tags
	return event
}

func hasTagsPrecondition(tags ...string) core.Precondition {
	payload, _ := json.Marshal(map[string]any{"tags": tags})
	return core.Precondition{Type: core.PreconditionHasTags, Payload: payload}
}

func TestTags_CommitCanonicalizesAndHashesTaggedEvents(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, t.TempDir(), testStoreOptions{})
	defer s.Close()
	untagged := commitTestEvent(t, s, "/plain/1", "t")
	tagged := newTaggedEvent("/enrollments/8", "enrolled", `["student:17", "course:2"]`)
	if err := s.Commit(ctx, []*core.Event{tagged}); err != nil {
		t.Fatal(err)
	}
	if tagged.Tags != `["course:2","student:17"]` || tagged.HashVersion != core.TaggedHashVersion {
		t.Fatalf("tags %q hash version %d", tagged.Tags, tagged.HashVersion)
	}
	if untagged.HashVersion != core.CurrentHashVersion || untagged.Tags != "" {
		t.Fatalf("untagged event changed: %+v", untagged)
	}
	raw := readEventLogDirectly(t, s)
	if raw[1].Tags != tagged.Tags || !core.HasValidHash(raw[1]) {
		t.Fatalf("persisted %+v", raw[1])
	}
	content := string(mustReadFile(t, logPath(s, s.storage.MainEventLogFile())))
	if strings.Count(content, `"tags"`) != 1 {
		t.Fatalf("untagged records must not carry tags: %s", content)
	}
	report, err := s.VerifyHashChain(ctx)
	if err != nil || !report.IsValid() {
		t.Fatalf("audit %+v %v", report, err)
	}
	for _, invalid := range []string{"null", "[]", `["a","a"]`, `["-a"]`, `[1]`, `"a"`, `["a b"]`, `["ä"]`} {
		if err := s.Commit(ctx, []*core.Event{newTaggedEvent("/x/1", "t", invalid)}); !errors.Is(err, core.ErrInvalidEvent) {
			t.Errorf("tags %s: %v", invalid, err)
		}
	}
}

func TestTags_HasTagsRequiresAllTagsOnOneEvent(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, t.TempDir(), testStoreOptions{})
	defer s.Close()
	commit := func(preconditions ...core.Precondition) error {
		return s.Commit(ctx, []*core.Event{newTestEvent("/guarded/1", "t", map[string]any{})}, preconditions...)
	}
	isFailed := func(err error) bool {
		var failed *core.PreconditionFailedError
		return errors.As(err, &failed) && failed.Type == core.PreconditionHasTags
	}
	// Only in the proposed batch: the batch itself is not visible.
	proposed := newTaggedEvent("/enrollments/1", "enrolled", `["course:2","student:17"]`)
	if err := s.Commit(ctx, []*core.Event{proposed}, hasTagsPrecondition("course:2", "student:17")); !isFailed(err) {
		t.Fatalf("tags of the proposed batch satisfied hasTags: %v", err)
	}
	// Split across two events.
	if err := s.Commit(ctx, []*core.Event{newTaggedEvent("/a/1", "t", `["course:2"]`), newTaggedEvent("/a/2", "t", `["student:17"]`)}); err != nil {
		t.Fatal(err)
	}
	if err := commit(hasTagsPrecondition("course:2", "student:17")); !isFailed(err) {
		t.Fatalf("tags split across two events satisfied hasTags: %v", err)
	}
	if err := commit(hasTagsPrecondition("course:2")); err != nil {
		t.Fatalf("single tag: %v", err)
	}
	// Whole tokens only.
	if err := commit(hasTagsPrecondition("course:")); !isFailed(err) {
		t.Fatalf("prefix matched: %v", err)
	}
	if err := commit(hasTagsPrecondition("Course:2")); !isFailed(err) {
		t.Fatalf("case-insensitive match: %v", err)
	}
	// Both on one event.
	if err := s.Commit(ctx, []*core.Event{newTaggedEvent("/a/3", "t", `["course:2","student:17","x"]`)}); err != nil {
		t.Fatal(err)
	}
	if err := commit(hasTagsPrecondition("student:17", "course:2")); err != nil {
		t.Fatalf("both tags on one event: %v", err)
	}
	for _, payload := range []string{`{}`, `{"tags":[]}`, `{"tags":null}`, `{"tags":"[\"a\"]"}`, `{"tags":["a","a"]}`, `{"tags":[1]}`, `{"tags":["-x"]}`} {
		err := commit(core.Precondition{Type: core.PreconditionHasTags, Payload: json.RawMessage(payload)})
		if !errors.Is(err, core.ErrInvalidPrecondition) {
			t.Errorf("payload %s: %v", payload, err)
		}
	}
}

// A hasTags commit queued behind an accepted commit of the same group sees
// that commit: earlier accepted commits are published first.
func TestTags_HasTagsSeesEarlierAcceptedCommitsOfTheQueue(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, t.TempDir(), testStoreOptions{})
	defer s.Close()
	first := newPendingCommit(ctx, []*core.Event{newTaggedEvent("/q/1", "t", `["k:1"]`)}, nil, nil, time.Now())
	second := newPendingCommit(ctx, []*core.Event{newTestEvent("/q/2", "t", map[string]any{})}, nil, []core.Precondition{hasTagsPrecondition("k:1")}, time.Now())
	group := &commitGroup{claimed: []*pendingCommit{first}, unpublishedKeys: map[string]struct{}{}, publishedSubjects: map[string]bool{}}
	if s.canJoinGroupWhileLocked(group, second) {
		t.Fatal("hasTags joined a group whose earlier events are unpublished")
	}
}

func TestTags_GuardsFailOnDamagedOrMissingTagIndex(t *testing.T) {
	ctx := context.Background()
	directory := t.TempDir()
	s := openTestStore(t, directory, testStoreOptions{})
	for position := 0; position < 50; position++ {
		if err := s.Commit(ctx, []*core.Event{newTaggedEvent("/e/1", "t", `["course:2","student:`+string(rune('a'+position%26))+`"]`)}); err != nil {
			t.Fatal(err)
		}
	}
	shard := filepath.Join(directory, layout.IndexesDirectory, "event-tags", layout.FormatCurrent.ShardFileName(core.TagShardNumber("course:2")))
	if err := os.Remove(shard); err != nil {
		t.Fatal(err)
	}
	err := s.Commit(ctx, []*core.Event{newTestEvent("/x/1", "t", map[string]any{})}, hasTagsPrecondition("course:2"))
	var failed *core.PreconditionFailedError
	if err == nil || errors.As(err, &failed) || !errors.Is(err, core.ErrIndexCorrupt) {
		t.Fatalf("a missing tag shard must fail the guard, got %v", err)
	}
	if raw := readEventLogDirectly(t, s); len(raw) != 50 {
		t.Fatalf("guarded commit wrote despite the damaged index: %d", len(raw))
	}
	// The repair scheduled after the guard restores the index.
	waitFor(t, "tag index repair", func() bool {
		return s.Commit(ctx, []*core.Event{newTestEvent("/x/2", "t", map[string]any{})}, hasTagsPrecondition("course:2")) == nil
	})
	s.Close()
}

func TestTags_TagIndexWriteFailureNeverAcceptsAConflictingCommit(t *testing.T) {
	ctx := context.Background()
	directory := t.TempDir()
	faults := &switchableFaults{}
	s := openTestStore(t, directory, testStoreOptions{faults: faults.injector()})
	var commitErr error
	faults.during(failAtNthCall("shard.write:event-tags", 1), func() {
		commitErr = s.Commit(ctx, []*core.Event{newTaggedEvent("/e/1", "enrolled", `["course:2"]`)})
	})
	if commitErr == nil {
		t.Fatal("tag index write failure was acknowledged")
	}
	// The store rejects further guarded writes instead of reading a
	// missing posting as absence.
	if err := s.Commit(ctx, []*core.Event{newTestEvent("/x/1", "t", map[string]any{})}, hasTagsPrecondition("course:2")); !errors.Is(err, core.ErrUnhealthy) {
		t.Fatalf("unhealthy store evaluated a guard: %v", err)
	}
	s.Close()
	reopened := openTestStore(t, directory, testStoreOptions{})
	defer reopened.Close()
	if len(readEventLogDirectly(t, reopened)) == 1 {
		if err := reopened.Commit(ctx, []*core.Event{newTestEvent("/x/1", "t", map[string]any{})}, hasTagsPrecondition("course:2")); err != nil {
			t.Fatalf("recovered tagged event invisible to hasTags: %v", err)
		}
	}
	assertConsistentWithEventLog(t, reopened)
}

func TestTags_SurviveRestartRebuildBackupAndErasure(t *testing.T) {
	ctx := context.Background()
	directory := t.TempDir()
	s := openTestStore(t, directory, testStoreOptions{})
	erasable := newTaggedEvent("/person/1", "registered", `["course:2"]`)
	erasable.Options.StoreDataAsReference = true
	if err := s.Commit(ctx, []*core.Event{erasable, newTaggedEvent("/person/2", "t", `["course:3"]`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Erase(ctx, "/person/1"); err != nil {
		t.Fatal(err)
	}
	check := func(label string, s *Store) {
		t.Helper()
		if err := s.Commit(ctx, nil, hasTagsPrecondition("course:2")); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		events, err := s.SelectEvents(ctx, core.EventSelector{Tags: []core.TagMatch{{Groups: [][]string{{"course:2", "course:3"}}}}})
		if err != nil || len(events) != 2 || events[0].Tags != `["course:2"]` {
			t.Fatalf("%s: %d %v", label, len(events), err)
		}
	}
	check("initial", s)
	if _, err := s.RebuildIndexes(ctx); err != nil {
		t.Fatal(err)
	}
	check("rebuild", s)
	backup, err := s.Backup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	reopened := openTestStore(t, directory, testStoreOptions{})
	check("restart", reopened)
	reopened.Close()

	var encoded strings.Builder
	if err := backup.EncodeJSON(&encoded); err != nil {
		t.Fatal(err)
	}
	decoded, err := core.DecodeBackup([]byte(encoded.String()))
	if err != nil {
		t.Fatal(err)
	}
	restored := openTestStore(t, t.TempDir(), testStoreOptions{})
	defer restored.Close()
	if err := restored.Restore(ctx, decoded); err != nil {
		t.Fatal(err)
	}
	check("restore", restored)
	assertConsistentWithEventLog(t, restored)
}

func TestTags_TamperingIsRejected(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, t.TempDir(), testStoreOptions{})
	tagged := newTaggedEvent("/a/1", "t", `["course:2"]`)
	if err := s.Commit(ctx, []*core.Event{newTestEvent("/a/0", "t", map[string]any{}), tagged}); err != nil {
		t.Fatal(err)
	}
	backup, err := s.Backup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	tamper := func(change func(events []*core.Event)) *core.Backup {
		copy := &core.Backup{Extended: backup.Extended}
		for _, event := range backup.Events {
			copy.Events = append(copy.Events, event.Clone())
		}
		change(copy.Events)
		return copy
	}
	cases := map[string]*core.Backup{
		"changed tag":           tamper(func(events []*core.Event) { events[1].Tags = `["course:3"]` }),
		"tag injected into v3":  tamper(func(events []*core.Event) { events[0].Tags = `["course:2"]` }),
		"removed tag":           tamper(func(events []*core.Event) { events[1].Tags = "" }),
		"downgraded version":    tamper(func(events []*core.Event) { events[1].HashVersion = core.CurrentHashVersion }),
		"non-canonical order":   tamper(func(events []*core.Event) { events[1].Tags = `["z","a"]` }),
		"non-canonical spacing": tamper(func(events []*core.Event) { events[1].Tags = `["course:2" ]` }),
	}
	for name, tampered := range cases {
		target := openTestStore(t, t.TempDir(), testStoreOptions{})
		if err := target.Restore(ctx, tampered); !errors.Is(err, core.ErrInvalidBackup) {
			t.Errorf("%s: restore accepted: %v", name, err)
		}
		target.Close()
	}

	// Tags injected into an untagged record of the log break the audit.
	for _, version := range []int{0, core.CurrentHashVersion} {
		event := &core.Event{Source: "s", Subject: "/a", Type: "t", Data: json.RawMessage(`{}`), HashVersion: version, PredecessorHash: core.ZeroHash}
		event.Hash = core.HashEvent(event)
		event.Tags = `["x"]`
		if core.HasValidHash(event) {
			t.Errorf("tags injected into hash version %d verified", version)
		}
	}
}

func TestTags_LegacyCommitIsolation(t *testing.T) {
	s := openTestStore(t, newTestDirectory(t, layout.FormatLegacy), testStoreOptions{})
	defer s.Close()
	valid := &queuedCommit{events: []*core.Event{newTaggedEvent("/a/1", "t", "")}}
	result := make(chan error, 1)
	var wait func()
	func() {
		s.writeMutex.Lock()
		defer s.writeMutex.Unlock()
		wait = queueCommits(t, s, []*queuedCommit{valid})
		go func() {
			result <- s.Commit(context.Background(), []*core.Event{newTaggedEvent("/a/2", "t", `["x"]`)})
		}()
		waitFor(t, "tag rejection or queue entry", func() bool {
			return len(result) > 0 || s.queuedCommitCount() == 2
		})
	}()
	wait()
	if valid.err != nil {
		t.Errorf("untagged commit failed: %v", valid.err)
	}
	err := <-result
	if !errors.Is(err, core.ErrInvalidEvent) {
		t.Fatalf("expected invalid event, got %v", err)
	}
}

func TestTags_LegacyFormatRejectsTags(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, newTestDirectory(t, layout.FormatLegacy), testStoreOptions{})
	defer s.Close()
	if err := s.Commit(ctx, []*core.Event{newTaggedEvent("/a/1", "t", `["x"]`)}); !errors.Is(err, core.ErrInvalidEvent) {
		t.Fatalf("legacy directory accepted tags: %v", err)
	}
	if raw := readEventLogDirectly(t, s); len(raw) != 0 {
		t.Fatalf("legacy directory wrote %d events", len(raw))
	}
}

func TestTags_FormatMarkerBlocksOlderWriters(t *testing.T) {
	directory := t.TempDir()
	s := openTestStore(t, directory, testStoreOptions{})
	s.Close()
	marker, err := layout.ReadFormatMarker(directory)
	if err != nil || marker.Version != 5 {
		t.Fatalf("marker %+v %v", marker, err)
	}
	future := layout.NewFormatMarker()
	future.Version = layout.CurrentFormatVersion + 1
	if err := fsutil.ReplaceAtomically(filepath.Join(directory, layout.FormatMarkerFile), future.Encode(), nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := tryOpenTestStore(directory, testStoreOptions{}); !errors.Is(err, core.ErrUnsupportedStorageFormat) {
		t.Fatalf("newer format opened: %v", err)
	}
}
