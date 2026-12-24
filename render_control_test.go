package main

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// gated waits for the file go<part> (go for a full render); spawns a child so a group kill shows.
const gated = `sleep 60 & echo $! > child$2.pid
while [ ! -f go$2 ]; do sleep 0.02; done
kill $!
[ -f fail$2 ] && exit 3
echo v$2 > $1.mp4`

func post(t *testing.T, l *Library, code int, path string) map[string]any {
	t.Helper()
	got, out := call(t, testServer(l), "POST", path, "")
	if got != code {
		t.Fatalf("POST %s: %d %v, want %d", path, got, out, code)
	}
	return out
}

func renderURL(j RenderJob, action string) string {
	return "/renders/" + strconv.FormatInt(j.ID, 10) + "/" + action
}

func release(dir string, names ...string) {
	for _, n := range names {
		os.WriteFile(filepath.Join(dir, n), nil, 0o644)
	}
}

// Rule 8: a running job is killed with its group and ends cancelled, not failed or requeued.
func TestCancelRunning(t *testing.T) {
	l := testLib(t)
	fastWorker(t)
	root := productionsRoot(t)
	dir := partProject(t, root, "a", gated)
	id := approvedParts(t, l, "a", 3)
	enqueue(t, l, id)
	stop := startWorker(t, l)
	pid := readPID(t, filepath.Join(dir, "child1.pid"))
	part1 := jobs(t, l, id)[0]
	started := time.Now()
	post(t, l, 200, renderURL(part1, "cancel"))
	eventually(t, "the process group to die", dead(pid))
	if took := time.Since(started); took > 2*time.Second {
		t.Fatal("cancel took ", took)
	}
	release(dir, "go2", "go3")
	got := settled(t, l, id)
	if labels(got) != "part 1:cancelled, part 2:done, part 3:done, merge:cancelled" || !strings.Contains(got[3].Error, "part 1") {
		t.Fatal(labels(got), got[3].Error)
	}
	if s := status(t, l, id).Status; s != "approved" {
		t.Fatal(s)
	}
	stop()
	// nothing left to requeue
	startWorker(t, l)
	time.Sleep(200 * time.Millisecond)
	if labels(jobs(t, l, id)) != labels(got) || status(t, l, id).Status != "approved" {
		t.Fatal(labels(jobs(t, l, id)), status(t, l, id).Status)
	}
	post(t, l, 400, renderURL(part1, "cancel"))
	post(t, l, 404, "/renders/999/cancel")
}

// Rules 8 and 10: queued jobs, and a whole production's queue.
func TestCancelQueued(t *testing.T) {
	l := testLib(t)
	root := productionsRoot(t)
	partProject(t, root, "a", "true")
	id := approvedParts(t, l, "a", 2)
	setStatus(t, l, id, "rendered")
	enqueue(t, l, id)
	js := jobs(t, l, id)
	post(t, l, 200, renderURL(js[2], "cancel")) // the merge alone
	if s := labels(jobs(t, l, id)); s != "part 1:queued, part 2:queued, merge:cancelled" {
		t.Fatal(s)
	}
	post(t, l, 200, renderURL(js[0], "cancel"))
	if s := labels(jobs(t, l, id)); s != "part 1:cancelled, part 2:queued, merge:cancelled" {
		t.Fatal(s)
	}
	l.pool.Exec(context.Background(), "DELETE FROM render_jobs")
	enqueue(t, l, id)
	js = jobs(t, l, id)
	post(t, l, 200, renderURL(js[1], "cancel"))
	if got := jobs(t, l, id); labels(got) != "part 1:queued, part 2:cancelled, merge:cancelled" || !strings.Contains(got[2].Error, "part 2") {
		t.Fatal(labels(got))
	}
	out := post(t, l, 200, "/productions/"+strconv.FormatInt(id, 10)+"/cancel-renders")
	if len(out["cancelled"].([]any)) != 1 || labels(jobs(t, l, id)) != "part 1:cancelled, part 2:cancelled, merge:cancelled" {
		t.Fatal(out, labels(jobs(t, l, id)))
	}
	// the batch never started: the earlier render still stands
	if s := status(t, l, id).Status; s != "rendered" {
		t.Fatal(s)
	}
	post(t, l, 404, "/productions/999/cancel-renders")
}

// Rule 10: a started batch that ends by cancellation goes back to approved.
func TestCancelProductionWhileRunning(t *testing.T) {
	l := testLib(t)
	fastWorker(t)
	root := productionsRoot(t)
	dir := partProject(t, root, "a", gated)
	id := approvedParts(t, l, "a", 2)
	enqueue(t, l, id)
	startWorker(t, l)
	pid := readPID(t, filepath.Join(dir, "child1.pid"))
	out := post(t, l, 200, "/productions/"+strconv.FormatInt(id, 10)+"/cancel-renders")
	if len(out["cancelled"].([]any)) != 3 {
		t.Fatal(out)
	}
	eventually(t, "the process group to die", dead(pid))
	if s := labels(settled(t, l, id)); s != "part 1:cancelled, part 2:cancelled, merge:cancelled" {
		t.Fatal(s)
	}
	if s := status(t, l, id).Status; s != "approved" {
		t.Fatal(s)
	}
}

// Rule 8: cancel and finish at the same moment end in one consistent state: either the part is done
// and its file is in parts/, or it is cancelled and the old file is untouched.
func TestCancelRacesFinish(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	fastWorker(t)
	root := productionsRoot(t)
	dir := partProject(t, root, "a", "echo new > $1.mp4; touch wrote\nwhile [ ! -f go ]; do sleep 0.02; done")
	id := approvedParts(t, l, "a", 1)
	enqueue(t, l, id)
	os.Mkdir(filepath.Join(dir, "parts"), 0o755)
	os.WriteFile(filepath.Join(dir, "parts", "01.mp4"), []byte("old"), 0o644)
	// the worker has a finished video; a cancel gets in before it records that
	renderBeat = time.Hour // the worker does not see the cancel until the script has ended well
	startWorker(t, l)
	eventually(t, "the video", func() bool { _, err := os.Stat(filepath.Join(dir, "wrote")); return err == nil })
	post(t, l, 200, renderURL(jobs(t, l, id)[0], "cancel"))
	// the merge is cancelled with the request, not when the part has died
	if s := labels(jobs(t, l, id)); s != "part 1:running, merge:cancelled" {
		t.Fatal(s)
	}
	release(dir, "go")
	got := settled(t, l, id)
	if labels(got) != "part 1:cancelled, merge:cancelled" || readFile(filepath.Join(dir, "parts", "01.mp4")) != "old" || got[0].OutputPath != "" {
		t.Fatal(labels(got), readFile(filepath.Join(dir, "parts", "01.mp4")))
	}
	// and the other order: finished first, the cancel is refused
	if _, err := l.CancelRender(ctx, got[0].ID); !isUserError(err) {
		t.Fatal(err)
	}
}

// Rules 8 and 11: a cancel the old server never acted on is not requeued.
func TestCancelRequestedSurvivesRestart(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	fastWorker(t)
	root := productionsRoot(t)
	dir := partProject(t, root, "a", "touch ran$2; echo v > $1.mp4")
	id := approvedParts(t, l, "a", 2)
	enqueue(t, l, id)
	if _, err := l.pool.Exec(ctx, `UPDATE render_jobs SET status = 'running' WHERE part = 1;
		UPDATE productions SET status = 'rendering'`); err != nil {
		t.Fatal(err)
	}
	post(t, l, 200, renderURL(jobs(t, l, id)[0], "cancel"))
	startWorker(t, l)
	if s := labels(settled(t, l, id)); s != "part 1:cancelled, part 2:done, merge:cancelled" {
		t.Fatal(s)
	}
	if _, err := os.Stat(filepath.Join(dir, "ran1")); err == nil || jobs(t, l, id)[0].StartedAt != nil {
		t.Fatal("cancelled job ran again")
	}
}

// Rules 7 and 12: priority then id; "top" moves a whole batch; status=queued lists in run order.
func TestMoveToTop(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	fastWorker(t)
	root := productionsRoot(t)
	ids := map[string]int64{}
	for _, name := range []string{"a", "b", "c"} {
		partProject(t, root, name, "echo "+name+"$2 >> ../order.txt; echo v > $1.mp4")
		ids[name] = approvedParts(t, l, name, 2)
		enqueue(t, l, ids[name])
	}
	order := func() (s []string) {
		_, out := call(t, testServer(l), "GET", "/renders?status=queued", "")
		for _, v := range out["renders"].([]any) {
			j := v.(map[string]any)
			s = append(s, j["title"].(string)+strconv.Itoa(int(j["part"].(float64))))
		}
		return
	}
	post(t, l, 200, renderURL(jobs(t, l, ids["b"])[1], "top"))
	if s := strings.Join(order(), " "); s != "b1 b2 b0 a1 a2 a0 c1 c2 c0" {
		t.Fatal(s)
	}
	post(t, l, 200, renderURL(jobs(t, l, ids["c"])[2], "top"))
	if s := strings.Join(order(), " "); s != "c1 c2 c0 b1 b2 b0 a1 a2 a0" {
		t.Fatal(s)
	}
	startWorker(t, l)
	for _, name := range []string{"a", "b", "c"} {
		settled(t, l, ids[name])
	}
	if s := readFile(filepath.Join(root, "order.txt")); s != "c1\nc2\nb1\nb2\na1\na2" {
		t.Fatal(s)
	}
	if _, err := l.MoveRenderTop(ctx, jobs(t, l, ids["a"])[0].ID); !isUserError(err) {
		t.Fatal("moved a finished job")
	}
	post(t, l, 404, "/renders/999/top")
}

// Rule 9.
func TestRetry(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	root := productionsRoot(t)
	partProject(t, root, "a", "true")
	project(t, root, "f", "true")
	id := approvedParts(t, l, "a", 3)
	full := approved(t, l, "f")
	enqueue(t, l, id)
	enqueue(t, l, full)
	js := jobs(t, l, id)
	post(t, l, 400, renderURL(js[0], "retry")) // still queued
	l.pool.Exec(ctx, "UPDATE render_jobs SET status = 'failed'")
	fail := func() {
		l.pool.Exec(ctx, "UPDATE render_jobs SET status = 'cancelled' WHERE status = 'queued'")
		setStatus(t, l, id, "failed")
	}
	setStatus(t, l, id, "failed")
	out := post(t, l, 200, renderURL(js[1], "retry"))
	got := jobs(t, l, id)[4:]
	if labels(got) != "part 1:queued, part 2:queued, part 3:queued, merge:queued" || got[0].BatchID != got[3].BatchID || got[0].BatchID == js[0].BatchID || out["kind"] != "merge" {
		t.Fatal(labels(got), out)
	}
	post(t, l, 400, renderURL(js[0], "retry")) // something is already queued
	fail()
	post(t, l, 200, renderURL(js[3], "retry"))
	if s := labels(jobs(t, l, id)[8:]); s != "part 1:queued, part 2:queued, part 3:queued, merge:queued" {
		t.Fatal(s)
	}
	post(t, l, 200, renderURL(jobs(t, l, full)[0], "retry"))
	if s := labels(jobs(t, l, full)); s != "full:failed, full:queued" {
		t.Fatal(s)
	}
	fail()
	l.pool.Exec(ctx, "UPDATE render_jobs SET status = 'done' WHERE id = $1", js[0].ID)
	post(t, l, 400, renderURL(js[0], "retry")) // done
	// edited since approval
	if _, err := l.UpdateProduction(ctx, id, ProductionUpdate{Beats: &[]Beat{{Narration: "x"}}}); err != nil {
		t.Fatal(err)
	}
	post(t, l, 400, renderURL(js[1], "retry"))
	// part_count no longer fits the job
	l.UpdateProduction(ctx, id, ProductionUpdate{PartCount: ptr(1)})
	approve(l, id)
	post(t, l, 400, renderURL(js[1], "retry"))
	l.UpdateProduction(ctx, id, ProductionUpdate{PartCount: ptr(0)})
	approve(l, id)
	post(t, l, 400, renderURL(js[3], "retry"))
	l.UpdateProduction(ctx, full, ProductionUpdate{PartCount: ptr(2)})
	approve(l, full)
	l.pool.Exec(ctx, "UPDATE render_jobs SET status = 'failed' WHERE production_id = $1", full)
	post(t, l, 400, renderURL(jobs(t, l, full)[0], "retry"))
	post(t, l, 404, "/renders/999/retry")
}

// Rules 8 and 12: state-changing routes refuse cross-site requests.
func TestRenderRoutesGuarded(t *testing.T) {
	l := testLib(t)
	h := testServer(l)
	for _, path := range []string{"/renders/1/cancel", "/renders/1/retry", "/renders/1/top", "/productions/1/cancel-renders"} {
		for k, v := range map[string]string{"Origin": "http://evil.example", "Sec-Fetch-Site": "cross-site"} {
			req := httptest.NewRequest("POST", "http://127.0.0.1"+path, nil)
			req.Header.Set(k, v)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != 403 {
				t.Error(path, k, w.Code)
			}
		}
	}
}

// Rules 5 and 8: ffmpeg runs under the same rules as a script. A fake one on RENDER_PATH shows them.
func TestMergeRunsLikeAScript(t *testing.T) {
	needFFmpeg(t)
	l := testLib(t)
	fastWorker(t)
	t.Setenv("DATABASE_URL", "postgres://secret")
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "ffmpeg"), []byte(`#!/bin/sh
/usr/bin/env > env.txt
( : >&3 ) 2>/dev/null && touch lockfd
sleep 60 & echo $! > child.pid
wait`+"\n"), 0o755)
	root := productionsRoot(t)
	realFFmpeg := lookTool("ffmpeg")
	dir := partProject(t, root, "a", "PATH="+filepath.Dir(realFFmpeg)+":$PATH\n"+clip)
	t.Setenv("RENDER_PATH", bin)
	id := approvedParts(t, l, "a", 1)
	enqueue(t, l, id)
	startWorker(t, l)
	pid := readPID(t, filepath.Join(dir, "child.pid"))
	if env := readFile(filepath.Join(dir, "env.txt")); strings.Contains(env, "secret") || !strings.Contains(env, "HF_HUB_OFFLINE=1") {
		t.Fatal("env not scrubbed: ", env)
	}
	if _, err := os.Stat(filepath.Join(dir, "lockfd")); err != nil {
		t.Fatal("ffmpeg does not hold the render lock")
	}
	post(t, l, 200, renderURL(jobs(t, l, id)[1], "cancel"))
	eventually(t, "ffmpeg's group to die", dead(pid))
	if s := labels(settled(t, l, id)); s != "part 1:done, merge:cancelled" {
		t.Fatal(s)
	}
	if s := status(t, l, id).Status; s != "approved" {
		t.Fatal(s)
	}
	renderTimeout = 2 * time.Second
	enqueue(t, l, id)
	got := settled(t, l, id)
	if m := got[len(got)-1]; m.Status != "failed" || !strings.Contains(m.Error, "timed out") {
		t.Fatal(m.Status, m.Error)
	}
}
