package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func lastJob(t *testing.T, l *Library, id int64) RenderJob {
	t.Helper()
	js := settled(t, l, id)
	return js[len(js)-1]
}

// A merge only uses parts rendered into the current project folder.
func TestMergeRejectsOtherFolder(t *testing.T) {
	needFFmpeg(t)
	l := testLib(t)
	ctx := context.Background()
	fastWorker(t)
	root := productionsRoot(t)
	partProject(t, root, "a", clip)
	b := partProject(t, root, "b", clip)
	id := approvedParts(t, l, "a", 2)
	startWorker(t, l)
	enqueue(t, l, id)
	if m := lastJob(t, l, id); m.Status != "done" {
		t.Fatal(m.Error)
	}
	// someone else's files are waiting in the other folder
	os.Mkdir(filepath.Join(b, "parts"), 0o755)
	for _, f := range []string{"01.mp4", "02.mp4"} {
		data, _ := os.ReadFile(filepath.Join(root, "a", "parts", f))
		os.WriteFile(filepath.Join(b, "parts", f), data, 0o644)
	}
	if _, err := l.UpdateProduction(ctx, id, ProductionUpdate{ProjectDir: ptr("b")}); err != nil {
		t.Fatal(err)
	}
	approve(l, id)
	enqueue(t, l, id, 1)
	if m := lastJob(t, l, id); m.Status != "failed" || !strings.Contains(m.Error, "part 2") {
		t.Fatal(m.Status, m.Error)
	}
}

// Two productions with parts may not share a folder, however it is spelled.
func TestPartsFolderNotShared(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	root := productionsRoot(t)
	partProject(t, root, "a", "true")
	os.Symlink(filepath.Join(root, "a"), filepath.Join(root, "alias"))
	id := approvedParts(t, l, "a", 2)
	for _, dir := range []string{"a", "alias"} {
		other := mustAdd(t, l, ProductionUpdate{Title: ptr("o"), ProjectDir: &dir, PartCount: ptr(2)})
		if _, err := l.EnqueueRender(ctx, id); !isUserError(err) || !strings.Contains(err.Error(), "production "+strconv.FormatInt(other.ID, 10)) {
			t.Fatal(dir, err)
		}
		if err := l.ArchiveProduction(ctx, other.ID); err != nil {
			t.Fatal(err)
		}
	}
	// archived ones and single renders do not count
	mustAdd(t, l, ProductionUpdate{Title: ptr("full"), ProjectDir: ptr("a")})
	enqueue(t, l, id)
}

// A part rendered when the story was split differently is not part of this split.
func TestMergeRejectsOtherSplit(t *testing.T) {
	needFFmpeg(t)
	l := testLib(t)
	ctx := context.Background()
	fastWorker(t)
	root := productionsRoot(t)
	partProject(t, root, "a", clip)
	id := approvedParts(t, l, "a", 3)
	startWorker(t, l)
	enqueue(t, l, id)
	settled(t, l, id)
	l.UpdateProduction(ctx, id, ProductionUpdate{PartCount: ptr(2)})
	approve(l, id)
	if n := status(t, l, id).PartsDone; n != 0 {
		t.Fatal("parts of the 3-way split counted: ", n)
	}
	enqueue(t, l, id, 1)
	if m := lastJob(t, l, id); m.Status != "failed" || !strings.Contains(m.Error, "part 2") {
		t.Fatal(m.Status, m.Error)
	}
	if n := status(t, l, id).PartsDone; n != 1 {
		t.Fatal(n)
	}
}

// Part jobs made before the column: waiting ones take the production's split, finished ones are unknown.
func TestMigratesPartJobs(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	for _, s := range []string{
		"ALTER TABLE render_jobs DROP COLUMN IF EXISTS part_count",
		"INSERT INTO productions (title, status, part_count) VALUES ('old', 'approved', 3)",
		`INSERT INTO render_jobs (production_id, kind, part, status) VALUES
			(1, 'part', 1, 'done'), (1, 'part', 2, 'queued'), (1, 'part', 3, 'running'), (1, 'merge', 0, 'queued')`,
	} {
		if _, err := l.pool.Exec(ctx, s); err != nil {
			t.Fatal(s, err)
		}
	}
	for range 2 {
		if err := initProductions(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	var got string
	if err := l.pool.QueryRow(ctx, "SELECT string_agg(part_count::text, ',' ORDER BY id) FROM render_jobs").Scan(&got); err != nil || got != "0,3,3,0" {
		t.Fatal(got, err)
	}
}

// One retry brings back everything that is missing; a merge alone is retried alone.
func TestRetryQueuesEveryMissingPart(t *testing.T) {
	needFFmpeg(t)
	l := testLib(t)
	fastWorker(t)
	root := productionsRoot(t)
	dir := partProject(t, root, "a", "[ -f fail$2 ] && exit 3\n"+clip)
	release(dir, "fail2", "fail3")
	id := approvedParts(t, l, "a", 3)
	startWorker(t, l)
	enqueue(t, l, id)
	js := settled(t, l, id)
	os.Remove(filepath.Join(dir, "fail2"))
	os.Remove(filepath.Join(dir, "fail3"))
	post(t, l, 200, renderURL(js[1], "retry"))
	if s := labels(settled(t, l, id)[4:]); s != "part 2:done, part 3:done, merge:done" {
		t.Fatal(s)
	}
	if s := status(t, l, id).Status; s != "rendered" {
		t.Fatal(s)
	}
	// all parts are there: retrying the old cancelled merge joins them, nothing else
	post(t, l, 200, renderURL(js[3], "retry"))
	if s := labels(settled(t, l, id)[7:]); s != "merge:done" {
		t.Fatal(s)
	}
	// retrying a part re-renders it, even if a later render of it is done
	post(t, l, 200, renderURL(js[1], "retry"))
	if s := labels(settled(t, l, id)[8:]); s != "part 2:done, merge:done" {
		t.Fatal(s)
	}
	// a part whose file is gone is missing too
	os.Remove(filepath.Join(dir, "parts", "01.mp4"))
	post(t, l, 200, renderURL(js[3], "retry"))
	if s := labels(settled(t, l, id)[10:]); s != "part 1:done, merge:done" {
		t.Fatal(s)
	}
}

// Cancelling a re-render leaves the good parts usable; a failed one still blocks (TestMergeNeedsEveryPart).
func TestCancelledJobsAreIgnored(t *testing.T) {
	needFFmpeg(t)
	l := testLib(t)
	fastWorker(t)
	root := productionsRoot(t)
	partProject(t, root, "a", clip)
	id := approvedParts(t, l, "a", 2)
	stop := startWorker(t, l)
	enqueue(t, l, id)
	settled(t, l, id)
	stop()
	enqueue(t, l, id)
	post(t, l, 200, "/productions/"+strconv.FormatInt(id, 10)+"/cancel-renders")
	if n := status(t, l, id).PartsDone; n != 2 {
		t.Fatal("parts_done after cancel: ", n)
	}
	startWorker(t, l)
	enqueue(t, l, id, 1)
	if m := lastJob(t, l, id); m.Status != "done" {
		t.Fatal(m.Error)
	}
}

// A job that does not end done leaves no render_<id>.mp4 behind.
func TestNoLeftoverVideo(t *testing.T) {
	l := testLib(t)
	fastWorker(t)
	root := productionsRoot(t)
	full := project(t, root, "f", "echo half > $1.mp4; exit 3")
	part := partProject(t, root, "p", "echo half > $1.mp4; [ $2 = 1 ] && exit 3; sleep 60")
	f := approved(t, l, "f")
	p := approvedParts(t, l, "p", 2)
	enqueue(t, l, f)
	enqueue(t, l, p)
	startWorker(t, l)
	eventually(t, "part 2 to write", func() bool {
		js := jobs(t, l, p)
		return js[1].Status == "running" && readFile(filepath.Join(part, "render_"+strconv.FormatInt(js[1].ID, 10)+".mp4")) != ""
	})
	post(t, l, 200, renderURL(jobs(t, l, p)[1], "cancel"))
	settled(t, l, p)
	for _, dir := range []string{full, part} {
		if left, _ := filepath.Glob(filepath.Join(dir, "render_*")); len(left) != 0 {
			t.Error(left)
		}
	}
}

// Full jobs have no batch_id: moving one must still work.
func TestMoveFullJobToTop(t *testing.T) {
	l := testLib(t)
	root := productionsRoot(t)
	project(t, root, "a", "true")
	a, b := approved(t, l, "a"), approved(t, l, "a")
	enqueue(t, l, a)
	j := enqueue(t, l, b)
	if got := post(t, l, 200, renderURL(j, "top")); got["priority"] != 1.0 {
		t.Fatal(got)
	}
	js, err := l.ListRenders(context.Background(), 0, 0, RenderFilter{Status: "queued"})
	if err != nil || js[0].ID != j.ID {
		t.Fatal(js, err)
	}
}

// A part is only ever read as an mp4: a playlist under that name is refused, not followed.
func TestPartPlaylistRefused(t *testing.T) {
	needFFmpeg(t)
	l := testLib(t)
	fastWorker(t)
	root := productionsRoot(t)
	partProject(t, root, "a", `if [ $2 = 2 ]; then printf 'ffconcat version 1.0\nfile 01.mp4\n' > "$1.mp4"; exit; fi
`+clip)
	id := approvedParts(t, l, "a", 2)
	enqueue(t, l, id)
	startWorker(t, l)
	if m := lastJob(t, l, id); m.Status != "failed" || !strings.Contains(m.Error, "cannot read part 2") {
		t.Fatal(m.Status, m.Error)
	}
}

// A cancel an earlier server never acted on is dealt with before any other job runs.
func TestRequestedCancelGoesFirst(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	fastWorker(t)
	root := productionsRoot(t)
	dir := partProject(t, root, "a", "while [ ! -f go ]; do sleep 0.02; done; echo v > $1.mp4")
	partProject(t, root, "b", "echo v > $1.mp4")
	a, b := approvedParts(t, l, "a", 1), approvedParts(t, l, "b", 1)
	enqueue(t, l, a)
	enqueue(t, l, b)
	if _, err := l.pool.Exec(ctx, "UPDATE render_jobs SET status = 'running' WHERE production_id = $1 AND kind = 'part'", b); err != nil {
		t.Fatal(err)
	}
	post(t, l, 200, renderURL(jobs(t, l, b)[0], "cancel"))
	startWorker(t, l)
	eventually(t, "the requested cancel", func() bool { return jobs(t, l, b)[0].Status == "cancelled" })
	if s := jobs(t, l, a)[0].Status; s == "done" {
		t.Fatal("cancel waited for another job")
	}
	release(dir, "go")
	settled(t, l, a)
}

// One production's jobs can be listed however many newer ones there are.
func TestRenderListByProduction(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	root := productionsRoot(t)
	partProject(t, root, "a", "true")
	partProject(t, root, "b", "true")
	a, b := approvedParts(t, l, "a", 3), approvedParts(t, l, "b", 100)
	enqueue(t, l, a)
	enqueue(t, l, b) // 101 newer jobs
	if _, err := l.pool.Exec(ctx, "UPDATE render_jobs SET status = 'done' WHERE production_id = $1 AND part = 1", a); err != nil {
		t.Fatal(err)
	}
	h := testServer(l)
	list := func(query string) []any {
		t.Helper()
		code, out := call(t, h, "GET", "/renders?"+query, "")
		if code != 200 {
			t.Fatal(query, code, out)
		}
		return out["renders"].([]any)
	}
	mine := "production_id=" + strconv.FormatInt(a, 10)
	for query, want := range map[string]int{
		mine: 4, mine + "&limit=2": 2, mine + "&limit=2&offset=3": 1, mine + "&status=queued": 3,
		mine + "&status=done": 1, "production_id=999": 0, "limit=200": 105, "production_id=": 50,
	} {
		if got := len(list(query)); got != want {
			t.Error(query, got, want)
		}
	}
	for _, v := range list(mine + "&status=queued") {
		if v.(map[string]any)["production_id"] != float64(a) {
			t.Fatal(v)
		}
	}
	for _, bad := range []string{"x", "-1", "0", "1.5", "0x1", "99999999999999999999"} {
		if code, _ := call(t, h, "GET", "/renders?production_id="+bad, ""); code != 400 {
			t.Error(bad, code)
		}
	}
	st, ct := mcp.NewInMemoryTransports()
	if _, err := newMCPServer(l).Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_renders", Arguments: map[string]any{"production_id": a, "status": "done"}})
	if err != nil || res.IsError || len(res.StructuredContent.(map[string]any)["renders"].([]any)) != 1 {
		t.Fatal(res, err)
	}
}
