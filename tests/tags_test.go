package tests

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/genesisdb-io/genesisdb/v2/packages/core"
	"github.com/genesisdb-io/genesisdb/v2/packages/query"
	"github.com/genesisdb-io/genesisdb/v2/packages/server/httpserver"
	"github.com/genesisdb-io/genesisdb/v2/packages/store"
)

// countingSource records how many events every selection loaded.
type countingSource struct {
	*store.Store
	mutex  sync.Mutex
	loaded int
}

func (source *countingSource) SelectEvents(ctx context.Context, selector core.EventSelector) ([]*core.Event, error) {
	events, err := source.Store.SelectEvents(ctx, selector)
	source.mutex.Lock()
	source.loaded += len(events)
	source.mutex.Unlock()
	return events, err
}

func openTagStore(t *testing.T, directory string) *store.Store {
	t.Helper()
	s, err := store.Open(directory, store.Options{EvaluateGDBQLPrecondition: query.EvaluatePrecondition, Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func seedTagStore(t *testing.T, s *store.Store) {
	t.Helper()
	var events []*core.Event
	for position := 0; position < 400; position++ {
		event := &core.Event{Source: "registrar", Subject: fmt.Sprintf("/enrollments/%d", position), Type: "enrolled", Data: []byte(fmt.Sprintf(`{"n":%d}`, position))}
		switch {
		case position%10 == 0:
			// untagged
		case position == 7:
			event.Tags = `["rare:1"]`
		default:
			event.Tags = fmt.Sprintf(`["course:%d","student:%d"]`, position%4, position%9)
		}
		if position%5 == 0 {
			event.Type = "dropped"
		}
		events = append(events, event)
	}
	if err := s.Commit(context.Background(), events); err != nil {
		t.Fatal(err)
	}
}

// scanMatches evaluates a tag predicate over every event, without indexes.
func scanMatches(events []*core.Event, matches func(tags map[string]bool, event *core.Event) bool) []string {
	ids := []string{}
	for _, event := range events {
		tags := map[string]bool{}
		for _, tag := range event.TagTokens() {
			tags[tag] = true
		}
		if matches(tags, event) {
			ids = append(ids, event.ID)
		}
	}
	return ids
}

func queryIDs(t *testing.T, source core.EventSource, text string) []string {
	t.Helper()
	result, err := query.Run(context.Background(), source, text)
	if err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	ids := []string{}
	for _, event := range result.([]*core.Event) {
		ids = append(ids, event.ID)
	}
	return ids
}

func TestTags_IndexedQueriesMatchALogScan(t *testing.T) {
	s := openTagStore(t, t.TempDir())
	defer s.Close()
	seedTagStore(t, s)
	all, err := s.FetchAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(tags map[string]bool, event *core.Event) bool{
		"(e.tags CONTAINS 'course:2' OR e.tags CONTAINS 'course:3')": func(tags map[string]bool, _ *core.Event) bool { return tags["course:2"] || tags["course:3"] },
		"(e.tags CONTAINS 'course:2') AND (e.tags CONTAINS 'student:4')": func(tags map[string]bool, _ *core.Event) bool {
			return tags["course:2"] && tags["student:4"]
		},
		"e.tags CONTAINS 'course:1' AND e.type IN ('dropped')": func(tags map[string]bool, event *core.Event) bool {
			return tags["course:1"] && event.Type == "dropped"
		},
		"e.tags contains 'course:1' OR e.type == 'dropped'": func(tags map[string]bool, event *core.Event) bool {
			return tags["course:1"] || event.Type == "dropped"
		},
		"e.tags CONTAINS 'rare:1' OR e.data.n == 10": func(tags map[string]bool, event *core.Event) bool {
			return tags["rare:1"] || strings.Contains(string(event.Data), `"n":10}`)
		},
		"e.tags CONTAINS 'course:2' AND e.tags CONTAINS 'student:4' OR e.tags CONTAINS 'rare:1'": func(tags map[string]bool, _ *core.Event) bool {
			return tags["course:2"] && tags["student:4"] || tags["rare:1"]
		},
		"((e.tags CONTAINS 'course:2' OR e.tags CONTAINS 'student:3') AND e.data.n > 200)": func(tags map[string]bool, event *core.Event) bool {
			var n int
			fmt.Sscanf(strings.TrimPrefix(string(event.Data), `{"n":`), "%d", &n)
			return (tags["course:2"] || tags["student:3"]) && n > 200
		},
		"e.tags CONTAINS 'course:20'": func(tags map[string]bool, _ *core.Event) bool { return tags["course:20"] },
		"e.tags CONTAINS 'Course:2'":  func(tags map[string]bool, _ *core.Event) bool { return tags["Course:2"] },
	}
	for condition, matches := range cases {
		want := scanMatches(all, matches)
		got := queryIDs(t, s, "STREAM e FROM events WHERE "+condition+" MAP { * }")
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %d events, scan %d", condition, len(got), len(want))
		}
		count, err := query.Run(context.Background(), s, "STREAM e FROM events WHERE "+condition+" MAP COUNT()")
		if err != nil || count != len(want) {
			t.Errorf("%s COUNT(): %v %v, scan %d", condition, count, err, len(want))
		}
	}
	untagged := scanMatches(all, func(tags map[string]bool, _ *core.Event) bool { return len(tags) == 0 })
	if len(untagged) != 40 {
		t.Fatalf("seed has %d untagged events", len(untagged))
	}

	counting := &countingSource{Store: s}
	if ids := queryIDs(t, counting, "STREAM e FROM events WHERE e.tags CONTAINS 'rare:1' MAP { * }"); len(ids) != 1 || counting.loaded != 1 {
		t.Fatalf("rare tag query returned %d and loaded %d events", len(ids), counting.loaded)
	}
	counting.loaded = 0
	if result, err := query.Run(context.Background(), counting, "STREAM e FROM events WHERE (e.tags CONTAINS 'course:2' OR e.tags CONTAINS 'course:3') AND e.tags CONTAINS 'student:4' MAP COUNT()"); err != nil || counting.loaded != 0 {
		t.Fatalf("tag COUNT() loaded %d events: %v %v", counting.loaded, result, err)
	}
	for _, condition := range []string{
		"e.subject == '/enrollments/2' AND e.tags CONTAINS 'course:2'",
		"e.tags CONTAINS 'course:2' AND e.subject == '/enrollments/2'",
	} {
		counting.loaded = 0
		ids := queryIDs(t, counting, "STREAM e FROM events WHERE "+condition+" MAP { * }")
		if len(ids) != 1 || counting.loaded != 1 {
			t.Errorf("%s returned %d and loaded %d events", condition, len(ids), counting.loaded)
		}
	}
	for _, invalid := range []string{
		"STREAM x FROM events WHERE x.type == 'enrolled' OR x.tags != 'course:2' MAP { * }",
		"STREAM e FROM events WHERE e.tags == 'course:2' MAP { * }",
		"STREAM e FROM events WHERE e.tags IN ('course:2') MAP { * }",
		"STREAM e FROM events WHERE e.tags CONTAINS ('course:2') MAP { * }",
		"STREAM e FROM events WHERE e.data.tags CONTAINS 'a' MAP { * }",
		"STREAM e FROM events WHERE e.tags CONTAINS ALL ('a', 'b') MAP { * }",
		"STREAM e FROM events WHERE e.tags CONTAINS ANY ('a', 'b') MAP { * }",
		"STREAM e FROM events WHERE (e.tags CONTAINS 'a' OR ()) MAP { * }",
		"STREAM e FROM events WHERE e.tags CONTAINS '-x' MAP { * }",
		"STREAM e FROM events WHERE (e.tags CONTAINS 'a b') MAP { * }",
		"STREAM e FROM events WHERE (e.tags CONTAINS 1) MAP { * }",
	} {
		if _, err := query.Parse(invalid); err == nil {
			t.Errorf("accepted %s", invalid)
		}
	}
}

func newTagServer(t *testing.T, s *store.Store) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(httpserver.New(s, httpserver.Options{AuthToken: "secret", Logger: quietLogger()}).Routes())
	t.Cleanup(server.Close)
	return server
}

func post(t *testing.T, server *httptest.Server, path, body string) (int, string) {
	t.Helper()
	request, _ := http.NewRequest(http.MethodPost, server.URL+path, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer secret")
	request.Header.Set("x-disable-ndjson", "1")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	content, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(content)
}

const enrollmentGuard = `{"type":"isQueryResultTrue","payload":{"query":"STREAM e FROM events WHERE e.type == 'enrolled' AND (e.tags CONTAINS 'course:2' AND e.tags CONTAINS 'student:17') MAP COUNT() == 0"}}`

func enroll(t *testing.T, server *httptest.Server, subject string) int {
	status, _ := post(t, server, "/api/v2/commit", `{"events":[{"source":"registrar","subject":"`+subject+`","type":"enrolled","tags":"[\"student:17\",\"course:2\"]","data":{}}],"preconditions":[`+enrollmentGuard+`]}`)
	return status
}

func TestTags_V1BackupRoundTrip(t *testing.T) {
	s := openTagStore(t, t.TempDir())
	defer s.Close()
	server := newTagServer(t, s)
	status := enroll(t, server, "/enrollments/1")
	if status != http.StatusOK {
		t.Fatalf("commit: %d", status)
	}
	request, err := http.NewRequest(http.MethodGet, server.URL+"/api/v1/backup/create", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer secret")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("backup: %d, %v", response.StatusCode, err)
	}
	restored := openTagStore(t, t.TempDir())
	defer restored.Close()
	status, result := post(t, newTagServer(t, restored), "/api/v1/backup/restore", string(body))
	if status != http.StatusOK {
		t.Fatalf("restore: %d %s", status, result)
	}
	backup, err := restored.Backup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(backup.Events) != 1 || backup.Events[0].Tags != `["course:2","student:17"]` || !core.HasValidHash(backup.Events[0]) {
		t.Fatal("v1 backup did not preserve tags and a valid hash")
	}
}

func TestTags_HTTPCommitQueryAndGuards(t *testing.T) {
	s := openTagStore(t, t.TempDir())
	defer s.Close()
	server := newTagServer(t, s)

	status, body := post(t, server, "/api/v2/commit", `{"events":[{"source":"registrar","subject":"/enrollments/8","type":"enrolled","tags":"[\"student:17\",\"course:2\"]","data":{}}]}`)
	if status != http.StatusOK || !strings.Contains(body, `"tags":"[\"course:2\",\"student:17\"]"`) {
		t.Fatalf("commit %d %s", status, body)
	}
	status, body = post(t, server, "/api/v2/query", `{"query":"STREAM e FROM events WHERE (e.tags CONTAINS 'course:2' OR e.tags CONTAINS 'course:3')"}`)
	if status != http.StatusOK || !strings.Contains(body, `"tags":"[\"course:2\",\"student:17\"]"`) {
		t.Fatalf("v2 query %d %s", status, body)
	}
	for _, tag := range []string{"course:2", "missing"} {
		request := fmt.Sprintf(`{"events":[{"source":"s","subject":"/v1/1","type":"t","data":{}}],"preconditions":[{"type":"hasTags","payload":{"tags":[%q]}}]}`, tag)
		status, body := post(t, server, "/api/v1/commit", request)
		if status != http.StatusInternalServerError || strings.TrimSpace(body) != "Failed to commit events: unknown precondition type: hasTags" {
			t.Errorf("v1 hasTags %q: %d %s", tag, status, body)
		}
	}
	for _, path := range []string{"/api/v1/query", "/api/v1/stream"} {
		request := `{"query":"STREAM e FROM events WHERE e.tags CONTAINS 'course:2'"}`
		if path == "/api/v1/stream" {
			request = `{"subject":"/"}`
		}
		status, body = post(t, server, path, request)
		if status != http.StatusOK || strings.Contains(body, "tags") || !strings.Contains(body, "/enrollments/8") {
			t.Fatalf("%s must answer without tags: %d %s", path, status, body)
		}
	}

	for name, event := range map[string]string{
		"raw array":       `"tags":["course:2"]`,
		"null":            `"tags":null`,
		"empty":           `"tags":"[]"`,
		"duplicate token": `"tags":"[\"a\",\"a\"]"`,
		"invalid token":   `"tags":"[\"a b\"]"`,
		"duplicate prop":  `"tags":"[\"a\"]","tags":"[\"b\"]"`,
		"mixed case":      `"tags":"[\"a\"]","Tags":"[\"b\"]"`,
		"escaped case":    `"T\u0041GS":"[\"a\"]","tags":"[\"b\"]"`,
		"escaped prop":    `"tags":"[\"a\"]","t\u0061gs":"[\"b\"]"`,
	} {
		status, body = post(t, server, "/api/v2/commit", `{"events":[{"source":"s","subject":"/x/1","type":"t",`+event+`,"data":{}}]}`)
		if status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, status, body)
		}
	}
	for name, precondition := range map[string]string{
		"hasTags string":  `{"type":"hasTags","payload":{"tags":"[\"a\"]"}}`,
		"repeated":        `{"type":"hasTags","payload":{"tags":["missing"],"tags":["course:2"]}}`,
		"case":            `{"type":"hasTags","payload":{"tags":["missing"],"Tags":["course:2"]}}`,
		"escaped":         `{"type":"hasTags","payload":{"tags":["missing"],"t\u0061gs":["course:2"]}}`,
		"hasTags empty":   `{"type":"hasTags","payload":{"tags":[]}}`,
		"hasTags invalid": `{"type":"hasTags","payload":{"tags":["a b"]}}`,
		"bad query":       `{"type":"isQueryResultTrue","payload":{"query":"STREAM e FROM events WHERE (e.tags CONTAINS 'a' OR ()) MAP COUNT() == 0"}}`,
		"tag equality":    `{"type":"isQueryResultTrue","payload":{"query":"STREAM e FROM events WHERE e.tags == 'course:2' MAP COUNT() == 0"}}`,
		"unknown type":    `{"type":"isTagged","payload":{}}`,
	} {
		status, body = post(t, server, "/api/v2/commit", `{"events":[{"source":"s","subject":"/x/1","type":"t","data":{}}],"preconditions":[`+precondition+`]}`)
		if status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, status, body)
		}
	}
	status, _ = post(t, server, "/api/v2/commit", `{"events":[{"source":"s","subject":"/x/1","type":"t","data":{}}],"preconditions":[{"type":"hasTags","payload":{"tags":["course:2","student:17"]}}]}`)
	if status != http.StatusOK {
		t.Fatalf("hasTags with both tags on one event: %d", status)
	}
	status, body = post(t, server, "/api/v2/commit", `{"events":[{"source":"s","subject":"/x/1","type":"t","data":{}}],"preconditions":[{"type":"hasTags","payload":{"tags":["course:2","student:18"]}}]}`)
	if status != http.StatusPreconditionFailed || !strings.Contains(body, `"type":"hasTags"`) {
		t.Fatalf("hasTags without a match: %d %s", status, body)
	}
	if status := enroll(t, server, "/enrollments/9"); status != http.StatusPreconditionFailed {
		t.Fatalf("second enrollment: %d", status)
	}
}

// Two concurrent enrollments of the same pair, guarded by the zero-count
// query: exactly one commits, the other gets 412. Repeated after restart,
// rebuild and restore, where the pair already exists.
func TestTags_ConcurrentGuardedEnrollmentsCommitOnce(t *testing.T) {
	directory := t.TempDir()
	s := openTagStore(t, directory)
	server := newTagServer(t, s)
	for round := 0; round < 5; round++ {
		pair := fmt.Sprintf(`"[\"student:%d\",\"course:2\"]"`, 100+round)
		guard := fmt.Sprintf(`{"type":"isQueryResultTrue","payload":{"query":"STREAM e FROM events WHERE e.type == 'enrolled' AND (e.tags CONTAINS 'course:2' AND e.tags CONTAINS 'student:%d') MAP COUNT() == 0"}}`, 100+round)
		statuses := make([]int, 8)
		var group sync.WaitGroup
		for worker := range statuses {
			group.Add(1)
			go func(worker int) {
				defer group.Done()
				statuses[worker], _ = post(t, server, "/api/v2/commit", fmt.Sprintf(`{"events":[{"source":"r","subject":"/enrollments/%d/%d","type":"enrolled","tags":%s,"data":{}}],"preconditions":[%s]}`, round, worker, pair, guard))
			}(worker)
		}
		group.Wait()
		committed, rejected := 0, 0
		for _, status := range statuses {
			switch status {
			case http.StatusOK:
				committed++
			case http.StatusPreconditionFailed:
				rejected++
			}
		}
		if committed != 1 || rejected != len(statuses)-1 {
			t.Fatalf("round %d: statuses %v", round, statuses)
		}
	}
	if status := enroll(t, server, "/enrollments/a"); status != http.StatusOK {
		t.Fatalf("first enrollment: %d", status)
	}
	backup, err := s.Backup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RebuildIndexes(context.Background()); err != nil {
		t.Fatal(err)
	}
	if status := enroll(t, server, "/enrollments/b"); status != http.StatusPreconditionFailed {
		t.Fatalf("after rebuild: %d", status)
	}
	server.Close()
	s.Close()

	reopened := openTagStore(t, directory)
	if status := enroll(t, newTagServer(t, reopened), "/enrollments/c"); status != http.StatusPreconditionFailed {
		t.Fatalf("after restart: %d", status)
	}
	reopened.Close()

	restored := openTagStore(t, t.TempDir())
	defer restored.Close()
	if err := restored.Restore(context.Background(), backup); err != nil {
		t.Fatal(err)
	}
	if status := enroll(t, newTagServer(t, restored), "/enrollments/d"); status != http.StatusPreconditionFailed {
		t.Fatalf("after restore: %d", status)
	}
	report, err := restored.VerifyHashChain(context.Background())
	if err != nil || !report.IsValid() {
		t.Fatalf("restored audit %+v %v", report, err)
	}
}
