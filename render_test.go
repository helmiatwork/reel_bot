package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func fastWorker(t *testing.T) {
	t.Helper()
	poll, beat, ping, timeout := renderPoll, renderBeat, renderPingTimeout, renderTimeout
	renderPoll, renderBeat, renderPingTimeout = 20*time.Millisecond, 50*time.Millisecond, 500*time.Millisecond
	t.Cleanup(func() { renderPoll, renderBeat, renderPingTimeout, renderTimeout = poll, beat, ping, timeout })
}

// startWorker runs a worker and stops it (waiting for it) at the end of the test.
func startWorker(t *testing.T, l *Library) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := l.StartRenderWorker(ctx)
	stop = func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("worker did not stop")
		}
	}
	t.Cleanup(stop)
	return stop
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func job(t *testing.T, l *Library, id int64) RenderJob {
	t.Helper()
	js, err := l.ListRenders(context.Background(), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range js {
		if j.ID == id {
			return j
		}
	}
	t.Fatalf("job %d not listed", id)
	return RenderJob{}
}

func finished(t *testing.T, l *Library, id int64) RenderJob {
	t.Helper()
	eventually(t, "job to finish", func() bool { s := job(t, l, id).Status; return s == "done" || s == "failed" })
	return job(t, l, id)
}

func readFile(path string) string {
	b, _ := os.ReadFile(path)
	return strings.TrimSpace(string(b))
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	var pid int
	eventually(t, path, func() bool {
		pid, _ = strconv.Atoi(readFile(path))
		return pid > 0
	})
	return pid
}

func dead(pid int) func() bool { return func() bool { return syscall.Kill(pid, 0) != nil } }

// Rule C.
func TestEnqueue(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	root := productionsRoot(t)
	project(t, root, "a", "true")
	p := mustAdd(t, l, ProductionUpdate{Title: ptr("a"), ProjectDir: ptr("a")})
	for _, s := range []string{"draft", "review"} {
		setStatus(t, l, p.ID, s)
		if _, err := l.EnqueueRender(ctx, p.ID); !isUserError(err) {
			t.Errorf("enqueue from %s: %v", s, err)
		}
	}
	for _, s := range []string{"approved", "rendered", "failed"} {
		setStatus(t, l, p.ID, s)
		var wg sync.WaitGroup
		var made atomic.Int32
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := l.EnqueueRender(ctx, p.ID); err == nil {
					made.Add(1)
				} else if !isUserError(err) {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		js, _ := l.ListRenders(ctx, 0, 0)
		active := 0
		for _, j := range js {
			if j.Status == "queued" {
				active++
			}
		}
		if made.Load() != 1 || active != 1 {
			t.Fatalf("from %s: %d enqueued, %d queued, want 1", s, made.Load(), active)
		}
		if _, err := l.pool.Exec(ctx, "UPDATE render_jobs SET status = 'done'"); err != nil {
			t.Fatal(err)
		}
	}
	// the database itself refuses a second active job
	queueJob(t, l, p.ID)
	if _, err := l.pool.Exec(ctx, "INSERT INTO render_jobs (production_id, status) VALUES ($1, 'running')", p.ID); err == nil {
		t.Fatal("unique index missing")
	}
	l.pool.Exec(ctx, "UPDATE render_jobs SET status = 'done'")
	// an edit after a render needs a new approval
	setStatus(t, l, p.ID, "rendered")
	if _, err := l.UpdateProduction(ctx, p.ID, ProductionUpdate{Beats: &[]Beat{{Narration: "new"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.EnqueueRender(ctx, p.ID); !isUserError(err) {
		t.Fatalf("edited production enqueued: %v", err)
	}
	if _, err := l.EnqueueRender(ctx, 999); !isUserError(err) {
		t.Fatal(err)
	}
}

// Rule D.
func TestProjectDirConfinement(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	for _, name := range []string{"..", ".", ".hidden", "a/b", "/abs", "-x", "a b", "a\n", "a;rm"} {
		if _, err := l.AddProduction(ctx, ProductionUpdate{Title: ptr("a"), ProjectDir: ptr(name)}); !isUserError(err) {
			t.Errorf("project_dir %q accepted: %v", name, err)
		}
	}
	root := productionsRoot(t)
	outside := t.TempDir()
	project(t, outside, "evil", "true")
	if err := os.Symlink(filepath.Join(outside, "evil"), filepath.Join(root, "linkdir")); err != nil {
		t.Fatal(err)
	}
	dir := project(t, root, "linkscript", "true")
	os.Remove(filepath.Join(dir, "full.sh"))
	if err := os.Symlink(filepath.Join(outside, "evil", "full.sh"), filepath.Join(dir, "full.sh")); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(root, "noscript"), 0o755)
	noexec := project(t, root, "noexec", "true")
	os.Chmod(filepath.Join(noexec, "full.sh"), 0o644)
	if err := os.Symlink(root, filepath.Join(root, "self")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"linkdir", "linkscript", "noscript", "noexec", "missing", "self"} {
		id := approved(t, l, name)
		if _, err := l.EnqueueRender(ctx, id); !isUserError(err) {
			t.Errorf("%s: enqueue: %v", name, err)
		}
	}
	empty := mustAdd(t, l, ProductionUpdate{Title: ptr("nodir")})
	approve(l, empty.ID)
	if _, err := l.EnqueueRender(ctx, empty.ID); !isUserError(err) {
		t.Errorf("empty project_dir: %v", err)
	}
	project(t, root, "good", "true")
	id := approved(t, l, "good")
	t.Setenv("PRODUCTIONS_DIR", "")
	if _, err := l.EnqueueRender(ctx, id); !isUserError(err) || !strings.Contains(err.Error(), "PRODUCTIONS_DIR") {
		t.Fatalf("unset PRODUCTIONS_DIR: %v", err)
	}
}

// Rule D: the folder is checked again when the job runs.
func TestWorkerRechecksProject(t *testing.T) {
	l := testLib(t)
	fastWorker(t)
	root := productionsRoot(t)
	outside := t.TempDir()
	project(t, outside, "evil", "touch ran")
	project(t, root, "a", "true")
	id := approved(t, l, "a")
	j, err := l.EnqueueRender(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(filepath.Join(root, "a"))
	os.Symlink(filepath.Join(outside, "evil"), filepath.Join(root, "a"))
	startWorker(t, l)
	if got := finished(t, l, j.ID); got.Status != "failed" {
		t.Fatalf("%+v", got)
	}
	if _, err := os.Stat(filepath.Join(outside, "evil", "ran")); err == nil {
		t.Fatal("script outside PRODUCTIONS_DIR ran")
	}
}

// Rule E.
func TestRenderRun(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	fastWorker(t)
	root := productionsRoot(t)
	extra := t.TempDir()
	t.Setenv("RENDER_PATH", extra)
	t.Setenv("DATABASE_URL", "postgres://secret")
	t.Setenv("SOME_API_KEY", "secret")
	t.Setenv("HF_HUB_OFFLINE", "0")
	dir := project(t, root, "ok", `/usr/bin/env > env.txt; echo "$# $1" > args.txt; pwd -P > cwd.txt; echo video > "$1.mp4"`)
	id := approved(t, l, "ok")
	j, err := l.EnqueueRender(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	startWorker(t, l)
	got := finished(t, l, j.ID)
	want := filepath.Join(dir, "render_"+strconv.FormatInt(j.ID, 10)+".mp4")
	if got.Status != "done" || got.OutputPath != want || got.StartedAt == nil || got.FinishedAt == nil {
		t.Fatalf("%+v want output %s", got, want)
	}
	p, _ := l.GetProduction(ctx, id)
	if p.Status != "rendered" || p.OutputPath != want {
		t.Fatalf("%+v", p.Production)
	}
	read := func(name string) string { return readFile(filepath.Join(dir, name)) }
	if read("args.txt") != "1 render_"+strconv.FormatInt(j.ID, 10) || read("cwd.txt") != dir {
		t.Fatalf("args %q cwd %q", read("args.txt"), read("cwd.txt"))
	}
	env := map[string]string{}
	for _, line := range strings.Split(read("env.txt"), "\n") {
		k, v, _ := strings.Cut(line, "=")
		env[k] = v
	}
	for k := range env {
		switch k {
		case "PATH", "HOME", "HF_HUB_OFFLINE", "PWD", "SHLVL", "_", "OLDPWD": // the last four are set by sh itself
		default:
			t.Errorf("leaked env %s", k)
		}
	}
	if !strings.HasPrefix(env["PATH"], extra+":") || env["HF_HUB_OFFLINE"] != "1" || env["HOME"] == "" {
		t.Fatalf("env: %v", env)
	}

	// video endpoint
	h := testServer(l)
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+path, nil))
		return w
	}
	url := "/productions/" + strconv.FormatInt(id, 10) + "/video"
	if w := get(url); w.Code != 200 || w.Body.String() != "video\n" || w.Header().Get("Content-Type") != "video/mp4" {
		t.Fatal(w.Code, w.Body.String(), w.Header())
	}
	secret := filepath.Join(t.TempDir(), "secret.mp4")
	os.WriteFile(secret, []byte("secret"), 0o644)
	os.Remove(want)
	os.Symlink(secret, want)
	if w := get(url); w.Code != 404 {
		t.Fatalf("symlink out of PRODUCTIONS_DIR served: %d", w.Code)
	}
	l.pool.Exec(ctx, "UPDATE productions SET output_path = $2 WHERE id = $1", id, secret)
	if w := get(url); w.Code != 404 {
		t.Fatalf("file outside PRODUCTIONS_DIR served: %d", w.Code)
	}
	l.pool.Exec(ctx, "UPDATE productions SET output_path = '' WHERE id = $1", id)
	if w := get(url); w.Code != 404 {
		t.Fatalf("no output: %d", w.Code)
	}
	if w := get("/productions/999/video"); w.Code != 404 {
		t.Fatal(w.Code)
	}
}

// Rule E: failures keep the tail of the output.
func TestRenderFailures(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	fastWorker(t)
	root := productionsRoot(t)
	project(t, root, "boom", `i=0; while [ $i -lt 2000 ]; do echo "noise $i"; i=$((i+1)); done; printf '\000\377 last words\n' >&2; exit 3`)
	project(t, root, "nofile", "echo did nothing")
	stale := project(t, root, "stale", "true")
	var jobs []RenderJob
	for _, d := range []string{"boom", "nofile", "stale"} {
		j, err := l.EnqueueRender(ctx, approved(t, l, d))
		if err != nil {
			t.Fatal(err)
		}
		jobs = append(jobs, j)
	}
	os.WriteFile(filepath.Join(stale, "render_"+strconv.FormatInt(jobs[2].ID, 10)+".mp4"), []byte("old"), 0o644)
	startWorker(t, l)
	boom := finished(t, l, jobs[0].ID)
	if boom.Status != "failed" || !strings.Contains(boom.Error, "exit status 3") || !strings.Contains(boom.Error, "last words") ||
		strings.Contains(boom.Error, "noise 1\n") || len(boom.Error) > 4500 {
		t.Fatalf("%s len %d: %.200s", boom.Status, len(boom.Error), boom.Error)
	}
	for _, j := range jobs[1:] {
		if got := finished(t, l, j.ID); got.Status != "failed" || !strings.Contains(got.Error, ".mp4") {
			t.Fatalf("exit 0 without a new video: %+v", got)
		}
	}
	p, _ := l.GetProduction(ctx, jobs[0].ProductionID)
	if p.Status != "failed" || p.OutputPath != "" {
		t.Fatalf("%+v", p.Production)
	}
	// failed after approval can be rendered again
	if _, err := l.EnqueueRender(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
}

// Rule E: the whole process group dies on timeout and on shutdown.
func TestRenderKilled(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	fastWorker(t)
	root := productionsRoot(t)
	body := "sleep 60 &\necho $! > child.pid\nwait"
	slow := project(t, root, "slow", body)
	renderTimeout = 500 * time.Millisecond
	j, err := l.EnqueueRender(ctx, approved(t, l, "slow"))
	if err != nil {
		t.Fatal(err)
	}
	stop := startWorker(t, l)
	if got := finished(t, l, j.ID); got.Status != "failed" || !strings.Contains(got.Error, "timed out") {
		t.Fatalf("%+v", got)
	} else if took := got.FinishedAt.Sub(*got.StartedAt); took > 3*time.Second { // the group dies at once, not after WaitDelay
		t.Fatalf("timeout took %s", took)
	}
	eventually(t, "child of timed out render to die", dead(readPID(t, filepath.Join(slow, "child.pid"))))
	stop()

	renderTimeout = time.Hour
	down := project(t, root, "down", body)
	j, err = l.EnqueueRender(ctx, approved(t, l, "down"))
	if err != nil {
		t.Fatal(err)
	}
	stop = startWorker(t, l)
	pid := readPID(t, filepath.Join(down, "child.pid"))
	stop()
	eventually(t, "child to die on shutdown", dead(pid))
	if got := job(t, l, j.ID); got.Status != "running" {
		t.Fatalf("a job cut by shutdown stays running until the next start requeues it: %+v", got)
	}
}

// Rule E: a background process left by a successful script does not outlive the job.
func TestRenderLeftoverChild(t *testing.T) {
	l := testLib(t)
	fastWorker(t)
	root := productionsRoot(t)
	dir := project(t, root, "bg", "sleep 60 &\necho $! > child.pid\necho v > $1.mp4")
	j, err := l.EnqueueRender(context.Background(), approved(t, l, "bg"))
	if err != nil {
		t.Fatal(err)
	}
	startWorker(t, l)
	if got := finished(t, l, j.ID); got.Status != "done" {
		t.Fatalf("%+v", got)
	}
	eventually(t, "leftover child to die", dead(readPID(t, filepath.Join(dir, "child.pid"))))
}

// Rule F: two processes sharing the database run one job at a time.
func TestOneRenderAcrossProcesses(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	fastWorker(t)
	root := productionsRoot(t)
	l2, err := OpenLibrary(ctx, os.Getenv("TEST_DATABASE_URL"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l2.pool.Close)
	startWorker(t, l)
	startWorker(t, l2)
	time.Sleep(100 * time.Millisecond)
	var jobs []RenderJob
	for _, d := range []string{"a", "b", "c", "d"} {
		project(t, root, d, `mkdir ../busy || exit 9; sleep 0.3; rmdir ../busy; echo v > $1.mp4`)
		j, err := l.EnqueueRender(ctx, approved(t, l, d))
		if err != nil {
			t.Fatal(err)
		}
		jobs = append(jobs, j)
	}
	for _, j := range jobs {
		if got := finished(t, l, j.ID); got.Status != "done" {
			t.Fatalf("%+v", got)
		}
	}
}

// Rule F: a 'running' job is requeued only when nobody holds the render lock.
func TestRequeueOnlyDeadJobs(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	fastWorker(t)
	root := productionsRoot(t)
	project(t, root, "a", "echo v > $1.mp4")
	j, err := l.EnqueueRender(ctx, approved(t, l, "a"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.pool.Exec(ctx, "UPDATE render_jobs SET status = 'running'"); err != nil {
		t.Fatal(err)
	}
	live, err := l.pool.Acquire(ctx) // stands for another process that is rendering
	if err != nil {
		t.Fatal(err)
	}
	defer live.Release()
	if _, err := live.Exec(ctx, "SELECT pg_advisory_lock($1)", renderLockKey); err != nil {
		t.Fatal(err)
	}
	startWorker(t, l)
	time.Sleep(time.Second) // longer than the requeue grace period
	if got := job(t, l, j.ID); got.Status != "running" {
		t.Fatalf("requeued a job another process is running: %+v", got)
	}
	if _, err := live.Exec(ctx, "SELECT pg_advisory_unlock($1)", renderLockKey); err != nil {
		t.Fatal(err)
	}
	if got := finished(t, l, j.ID); got.Status != "done" {
		t.Fatalf("%+v", got)
	}
}

// Rule F: losing the lock connection stops the render, so another process cannot overlap it.
func TestLostLockKillsRender(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	fastWorker(t)
	root := productionsRoot(t)
	dir := project(t, root, "a", "sleep 60 &\necho $! > child.pid\nwait")
	if _, err := l.EnqueueRender(ctx, approved(t, l, "a")); err != nil {
		t.Fatal(err)
	}
	stop := startWorker(t, l)
	pid := readPID(t, filepath.Join(dir, "child.pid"))
	os.Remove(filepath.Join(dir, "child.pid"))
	if _, err := l.pool.Exec(ctx, "SELECT pg_terminate_backend(pid) FROM pg_locks WHERE locktype = 'advisory' AND granted AND database = (SELECT oid FROM pg_database WHERE datname = current_database())"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "render to die with its lock", dead(pid))
	pid2 := readPID(t, filepath.Join(dir, "child.pid")) // the same job, requeued and started again
	stop()
	eventually(t, "second run to die", dead(pid2))
}
