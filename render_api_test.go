package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Rule 12.
func TestRenderList(t *testing.T) {
	l := testLib(t)
	fastWorker(t)
	root := productionsRoot(t)
	partProject(t, root, "a", "sleep 0.2; [ $2 = 2 ] && exit 3; echo v > $1.mp4")
	id := approvedParts(t, l, "a", 2)
	enqueue(t, l, id)
	h := testServer(l)
	list := func(query string) []any {
		t.Helper()
		code, out := call(t, h, "GET", "/renders"+query, "")
		if code != 200 {
			t.Fatal(query, code, out)
		}
		return out["renders"].([]any)
	}
	first := list("?status=queued")[0].(map[string]any)
	if first["title"] != "a" || first["kind"] != "part" || first["part"] != 1.0 || first["batch_id"].(float64) == 0 ||
		first["priority"] != 0.0 || first["duration_seconds"] != nil || first["cancel_requested"] != false {
		t.Fatal(first)
	}
	startWorker(t, l)
	settled(t, l, id)
	done := list("?status=done")
	if len(done) != 1 || len(list("?status=failed")) != 1 || len(list("?status=cancelled")) != 1 || len(list("?status=queued")) != 0 {
		t.Fatal(done)
	}
	if d := done[0].(map[string]any)["duration_seconds"].(float64); d < 0.15 || d > 10 {
		t.Fatal("duration ", d)
	}
	if code, _ := call(t, h, "GET", "/renders?status=nope", ""); code != 400 {
		t.Fatal(code)
	}
	if _, out := call(t, h, "GET", "/productions/1", ""); out["parts_done"] != 1.0 || out["part_count"] != 2.0 {
		t.Fatal(out)
	}
}

// Rule 12: only done jobs, confined .mp4, and a part only while the job is its part's latest done one.
func TestRenderVideo(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	fastWorker(t)
	root := productionsRoot(t)
	dir := partProject(t, root, "a", "[ -f fail ] && exit 3; echo $1 > $1.mp4")
	full := project(t, root, "f", "echo whole > $1.mp4")
	id := approvedParts(t, l, "a", 1)
	h := testServer(l)
	get := func(job int64) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/renders/"+strconv.FormatInt(job, 10)+"/video", nil))
		return w
	}
	part := func() RenderJob {
		enqueue(t, l, id)
		js := settled(t, l, id)
		return js[len(js)-2]
	}
	fj := enqueue(t, l, approved(t, l, "f"))
	enqueue(t, l, id)
	old := jobs(t, l, id)[0]
	if w := get(old.ID); w.Code != 404 {
		t.Fatal("queued job served: ", w.Code)
	}
	startWorker(t, l)
	settled(t, l, id)
	finished(t, l, fj.ID)
	if w := get(fj.ID); w.Code != 200 || w.Body.String() != "whole\n" || w.Header().Get("Content-Type") != "video/mp4" {
		t.Fatal(w.Code, w.Body.String())
	}
	name := func(j RenderJob) string { return "render_" + strconv.FormatInt(j.ID, 10) + "\n" }
	if w := get(old.ID); w.Code != 200 || w.Body.String() != name(old) {
		t.Fatal(w.Code, w.Body.String())
	}
	current := part()
	if w := get(old.ID); w.Code != 404 {
		t.Fatal("replaced part served by the old job: ", w.Code)
	}
	if w := get(current.ID); w.Code != 200 || w.Body.String() != name(current) {
		t.Fatal(w.Code, w.Body.String())
	}
	// a failed re-render leaves the file, and the last done job keeps serving it
	os.WriteFile(filepath.Join(dir, "fail"), nil, 0o644)
	failed := part()
	if w := get(current.ID); w.Code != 200 || get(failed.ID).Code != 404 {
		t.Fatal(w.Code)
	}
	secret := filepath.Join(t.TempDir(), "secret.mp4")
	os.WriteFile(secret, []byte("secret"), 0o644)
	os.Remove(filepath.Join(dir, "parts", "01.mp4"))
	os.Symlink(secret, filepath.Join(dir, "parts", "01.mp4"))
	if w := get(current.ID); w.Code != 404 {
		t.Fatal("served out of PRODUCTIONS_DIR: ", w.Code)
	}
	l.pool.Exec(ctx, "UPDATE render_jobs SET status = 'running' WHERE id = $1", fj.ID)
	if get(fj.ID).Code != 404 {
		t.Fatal("served a job that is not done")
	}
	l.pool.Exec(ctx, "UPDATE render_jobs SET status = 'done' WHERE id = $1", fj.ID)
	l.pool.Exec(ctx, "UPDATE render_jobs SET output_path = $2 WHERE id = $1", fj.ID, filepath.Join(full, "full.sh"))
	if get(fj.ID).Code != 404 || get(999).Code != 404 {
		t.Fatal("served a non-mp4 or a missing job")
	}
}

// Rule 13.
func TestRenderMCP(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	root := productionsRoot(t)
	partProject(t, root, "a", "true")
	id := approvedParts(t, l, "a", 3)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := newMCPServer(l).Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	tool := func(name string, args map[string]any) map[string]any {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError {
			t.Fatal(name, err, res)
		}
		return res.StructuredContent.(map[string]any)
	}
	tool("enqueue_render", map[string]any{"id": id, "parts": []int{2}})
	js := jobs(t, l, id)
	if labels(js) != "part 2:queued, merge:queued" {
		t.Fatal(labels(js))
	}
	tool("move_render_top", map[string]any{"id": js[0].ID})
	got := tool("list_renders", map[string]any{"status": "queued"})["renders"].([]any)[0].(map[string]any)
	if got["priority"] != 1.0 || got["title"] != "a" || got["kind"] != "part" {
		t.Fatal(got)
	}
	if tool("cancel_render", map[string]any{"id": js[0].ID})["status"] != "cancelled" {
		t.Fatal("not cancelled")
	}
	if tool("retry_render", map[string]any{"id": js[0].ID})["kind"] != "merge" {
		t.Fatal("no new batch")
	}
	if tool("get_production", map[string]any{"id": id})["part_count"] != 3.0 {
		t.Fatal("part_count")
	}
	tool("update_production", map[string]any{"id": approved(t, l, "a"), "part_count": 4})
	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools.Tools {
		if tl.Name == "approve_production" {
			t.Fatal("MCP must not approve")
		}
	}
}
