package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// approve signs off the version that is current now.
func approve(l *Library, id int64) (ProductionDetail, error) {
	var seen time.Time
	l.pool.QueryRow(context.Background(), "SELECT updated_at FROM productions WHERE id = $1", id).Scan(&seen)
	if seen.IsZero() {
		seen = time.Now()
	}
	return l.ApproveProduction(context.Background(), id, seen)
}

// TestHelperRenderServer is not a test: it is the server process TestOrphanedRenderBlocksNext kills.
func TestHelperRenderServer(t *testing.T) {
	if os.Getenv("REELBOT_HELPER") == "" {
		t.Skip("helper process only")
	}
	l, err := OpenLibrary(context.Background(), os.Getenv("TEST_DATABASE_URL"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	renderPoll = 20 * time.Millisecond
	l.StartRenderWorker(context.Background())
	time.Sleep(time.Minute)
}

// A SIGKILLed server leaves full.sh running: the next server must not render until it has ended.
func TestOrphanedRenderBlocksNext(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	fastWorker(t)
	root := productionsRoot(t)
	dir := project(t, root, "a", `mkdir ../busy || { echo x > ../overlap; exit 9; }
echo $$ > pid
sleep 3
rmdir ../busy
echo v > $1.mp4`)
	j, err := l.EnqueueRender(ctx, approved(t, l, "a"))
	if err != nil {
		t.Fatal(err)
	}
	helper := exec.Command(os.Args[0], "-test.run=^TestHelperRenderServer$")
	helper.Env = append(os.Environ(), "REELBOT_HELPER=1")
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { helper.Process.Kill() })
	pid := readPID(t, filepath.Join(dir, "pid"))
	helper.Process.Kill()
	helper.Wait()
	startWorker(t, l)
	time.Sleep(1500 * time.Millisecond) // well past the requeue grace, well before the orphan ends
	if got := job(t, l, j.ID); got.Status != "queued" || dead(pid)() {
		t.Fatalf("job must wait, queued, while the orphan runs: %+v (orphan dead: %v)", got, dead(pid)())
	}
	if got := finished(t, l, j.ID); got.Status != "done" {
		t.Fatalf("%+v", got)
	}
	if _, err := os.Stat(filepath.Join(root, "overlap")); err == nil {
		t.Fatal("two renders overlapped")
	}
}

// A new lock holder gives the old one time to notice and stop before requeueing its job.
func TestRequeueWaitsForGrace(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	fastWorker(t)
	renderPingTimeout = 1500 * time.Millisecond
	root := productionsRoot(t)
	project(t, root, "a", "echo v > $1.mp4")
	j, err := l.EnqueueRender(ctx, approved(t, l, "a"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.pool.Exec(ctx, "UPDATE render_jobs SET status = 'running'"); err != nil {
		t.Fatal(err)
	}
	startWorker(t, l)
	time.Sleep(700 * time.Millisecond)
	if got := job(t, l, j.ID); got.Status != "running" {
		t.Fatalf("requeued before the grace period: %+v", got)
	}
	if got := finished(t, l, j.ID); got.Status != "done" {
		t.Fatalf("%+v", got)
	}
}

func TestArchivedNotEnqueued(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	root := productionsRoot(t)
	project(t, root, "a", "true")
	id := approved(t, l, "a")
	if err := l.ArchiveProduction(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := l.EnqueueRender(ctx, id); !isUserError(err) {
		t.Fatalf("archived production enqueued: %v", err)
	}
}

func TestVideoMustBeMP4(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	root := productionsRoot(t)
	dir := project(t, root, "a", "true")
	id := approved(t, l, "a")
	if _, err := l.pool.Exec(ctx, "UPDATE productions SET output_path = $2 WHERE id = $1", id, filepath.Join(dir, "full.sh")); err != nil {
		t.Fatal(err)
	}
	url := "/productions/" + strconv.FormatInt(id, 10) + "/video"
	if code, _ := call(t, testServer(l), "GET", url, ""); code != 404 {
		t.Fatalf("non-mp4 served: %d", code)
	}
}

// A busy database must not look like a lost lock, and SIGHUP must not stop the server.
func TestServeDefaults(t *testing.T) {
	if renderPingTimeout < 15*time.Second {
		t.Errorf("ping timeout %s", renderPingTimeout)
	}
	if len(stopSignals) != 2 || stopSignals[0] != os.Interrupt || stopSignals[1].String() != "terminated" {
		t.Errorf("stop signals %v", stopSignals)
	}
}
