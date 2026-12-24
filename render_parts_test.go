package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// clip writes a real, tiny mp4 as <name>.mp4 (name is $1). $2 is the part: a file size<part>, rate<part>,
// hz<part> or noaudio<part> in the project folder changes that part's streams.
const clip = `size=64x64; [ -f size$2 ] && size=$(cat size$2)
rate=10; [ -f rate$2 ] && rate=$(cat rate$2)
hz=44100; [ -f hz$2 ] && hz=$(cat hz$2)
codec=mpeg4; [ -f codec$2 ] && codec=$(cat codec$2)
extra=; [ -f ts$2 ] && extra="-video_track_timescale $(cat ts$2)"
[ -f pix$2 ] && extra="$extra -pix_fmt $(cat pix$2)"
if [ -f noaudio$2 ]; then
  exec ffmpeg -v error -nostdin -f lavfi -i testsrc=size=$size:rate=$rate -t 0.5 -c:v mpeg4 "$1.mp4"
fi
ffmpeg -v error -nostdin -f lavfi -i testsrc=size=$size:rate=$rate -f lavfi -i sine=sample_rate=$hz -t 0.5 -c:v $codec $extra -c:a aac -shortest "$1.mp4"`

func needFFmpeg(t *testing.T) {
	t.Helper()
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin, " not installed")
		}
	}
}

// partProject makes PRODUCTIONS_DIR/<name>/part.sh with the given shell body.
func partProject(t *testing.T, root, name, body string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "part.sh"), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func approvedParts(t *testing.T, l *Library, dir string, n int) int64 {
	t.Helper()
	p := mustAdd(t, l, ProductionUpdate{Title: ptr(dir), ProjectDir: &dir, PartCount: &n})
	if _, err := approve(l, p.ID); err != nil {
		t.Fatal(err)
	}
	return p.ID
}

// jobs lists a production's jobs, oldest first.
func jobs(t *testing.T, l *Library, id int64) []RenderJob {
	t.Helper()
	all, err := l.ListRenders(context.Background(), 200, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []RenderJob
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].ProductionID == id {
			out = append(out, all[i])
		}
	}
	return out
}

// label is "part 1:done" or "merge:queued".
func labels(js []RenderJob) string {
	var s []string
	for _, j := range js {
		k := j.Kind
		if k == "part" {
			k += " " + strconv.Itoa(j.Part)
		}
		s = append(s, k+":"+j.Status)
	}
	return strings.Join(s, ", ")
}

func settled(t *testing.T, l *Library, id int64) []RenderJob {
	t.Helper()
	eventually(t, "queue of the production to drain", func() bool {
		s := labels(jobs(t, l, id))
		return !strings.Contains(s, "queued") && !strings.Contains(s, "running")
	})
	return jobs(t, l, id)
}

func status(t *testing.T, l *Library, id int64) ProductionDetail {
	t.Helper()
	p, err := l.GetProduction(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func enqueue(t *testing.T, l *Library, id int64, parts ...int) RenderJob {
	t.Helper()
	j, err := l.EnqueueRender(context.Background(), id, parts...)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

// Rule 3.
func TestEnqueueParts(t *testing.T) {
	l := testLib(t)
	h := testServer(l)
	root := productionsRoot(t)
	partProject(t, root, "a", "true")
	id := approvedParts(t, l, "a", 3)
	url := "/productions/" + strconv.FormatInt(id, 10) + "/render"
	for _, body := range []string{`{"parts":[0]}`, `{"parts":[4]}`, `{"parts":[-1]}`, `{"parts":[1,1]}`, `{"parts":"1"}`,
		`{"parts":[1.5]}`, `{"parts":[1e30]}`, `{"nope":1}`, `[1]`} {
		if code, out := call(t, h, "POST", url, body); code != 400 {
			t.Error(body, code, out)
		}
	}
	if got := jobs(t, l, id); len(got) != 0 {
		t.Fatal("rejected enqueue left jobs: ", labels(got))
	}
	code, out := call(t, h, "POST", url, `{"parts":[3,1]}`)
	if code != 200 || out["kind"] != "merge" {
		t.Fatal(code, out)
	}
	got := jobs(t, l, id)
	if labels(got) != "part 1:queued, part 3:queued, merge:queued" || got[0].BatchID != got[2].BatchID || got[1].BatchID != got[2].BatchID {
		t.Fatal(labels(got), got)
	}
	if code, _ := call(t, h, "POST", url, `{"parts":[2]}`); code != 400 {
		t.Fatal("enqueued while queued")
	}
	for _, body := range []string{"", `{}`, `{"parts":[]}`} {
		l.pool.Exec(context.Background(), "DELETE FROM render_jobs")
		if code, out := call(t, h, "POST", url, body); code != 200 {
			t.Fatal(body, code, out)
		}
		if s := labels(jobs(t, l, id)); s != "part 1:queued, part 2:queued, part 3:queued, merge:queued" {
			t.Fatal(body, s)
		}
	}
	// full.sh is not enough for parts
	project(t, root, "full", "true")
	if _, err := l.EnqueueRender(context.Background(), approvedParts(t, l, "full", 2)); !isUserError(err) || !strings.Contains(err.Error(), "part.sh") {
		t.Fatal(err)
	}
	// parts make no sense for a single render
	if _, err := l.EnqueueRender(context.Background(), approved(t, l, "full"), 1); !isUserError(err) {
		t.Fatal(err)
	}
	// approval is still required
	p := mustAdd(t, l, ProductionUpdate{Title: ptr("d"), ProjectDir: ptr("a"), PartCount: ptr(2)})
	if _, err := l.EnqueueRender(context.Background(), p.ID); !isUserError(err) {
		t.Fatal(err)
	}
}

// Rules 4, 5 and 10: parts run in order, each file lands in parts/, then they are joined.
func TestPartsRenderAndMerge(t *testing.T) {
	needFFmpeg(t)
	l := testLib(t)
	fastWorker(t)
	t.Setenv("DATABASE_URL", "postgres://secret")
	root := productionsRoot(t)
	dir := partProject(t, root, "o'brien", "true")
	os.RemoveAll(dir)
	// a quote in the path must survive the concat list
	root = filepath.Join(root, "it's")
	os.Mkdir(root, 0o755)
	t.Setenv("PRODUCTIONS_DIR", root)
	dir = partProject(t, root, "a", `echo "$# $2 $DATABASE_URL" >> args.txt
`+clip)
	id := approvedParts(t, l, "a", 3)
	merge := enqueue(t, l, id)
	startWorker(t, l)
	got := settled(t, l, id)
	if labels(got) != "part 1:done, part 2:done, part 3:done, merge:done" {
		t.Fatal(labels(got), got[0].Error, got[len(got)-1].Error)
	}
	if s := readFile(filepath.Join(dir, "args.txt")); s != "2 1 \n2 2 \n2 3" {
		t.Fatalf("script args or env: %q", s)
	}
	for i, name := range []string{"01.mp4", "02.mp4", "03.mp4"} {
		if want := filepath.Join(dir, "parts", name); got[i].OutputPath != want || readFile(want) == "" {
			t.Fatal(got[i].OutputPath, want)
		}
		if _, err := os.Stat(filepath.Join(dir, "render_"+strconv.FormatInt(got[i].ID, 10)+".mp4")); err == nil {
			t.Error("part output not moved")
		}
	}
	want := filepath.Join(dir, "render_"+strconv.FormatInt(merge.ID, 10)+".mp4")
	p := status(t, l, id)
	if p.Status != "rendered" || p.OutputPath != want || p.PartsDone != 3 {
		t.Fatal(p.Status, p.OutputPath, p.PartsDone)
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "default=nw=1:nk=1", want).Output()
	if d, _ := strconv.ParseFloat(strings.TrimSpace(string(out)), 64); err != nil || d < 1.3 || d > 1.8 {
		t.Fatalf("merged duration %s %v", out, err)
	}

	// a failed re-render keeps the old file, cancels the merge and names the part (rules 4 and 6)
	before := readFile(filepath.Join(dir, "parts", "02.mp4"))
	os.WriteFile(filepath.Join(dir, "part.sh"), []byte("#!/bin/sh\n[ $2 = 2 ] && { echo half > $1.mp4; exit 3; }\n"+clip+"\n"), 0o755)
	enqueue(t, l, id, 2, 3)
	got = settled(t, l, id)[4:]
	if labels(got) != "part 2:failed, part 3:done, merge:cancelled" || !strings.Contains(got[2].Error, "part 2") {
		t.Fatal(labels(got), got[2].Error)
	}
	if readFile(filepath.Join(dir, "parts", "02.mp4")) != before {
		t.Fatal("failed render replaced the old part")
	}
	if p = status(t, l, id); p.Status != "failed" || p.OutputPath != want || p.PartsDone != 2 {
		t.Fatal(p.Status, p.OutputPath, p.PartsDone)
	}
}

// Rule 5: the merge wants every part's latest job done and its file there.
func TestMergeNeedsEveryPart(t *testing.T) {
	needFFmpeg(t)
	l := testLib(t)
	fastWorker(t)
	root := productionsRoot(t)
	dir := partProject(t, root, "a", `[ -f fail$2 ] && exit 3
`+clip)
	id := approvedParts(t, l, "a", 2)
	startWorker(t, l)
	merged := func() RenderJob {
		js := settled(t, l, id)
		return js[len(js)-1]
	}
	// part 2 never rendered
	enqueue(t, l, id, 1)
	if m := merged(); m.Status != "failed" || !strings.Contains(m.Error, "part 2") {
		t.Fatal(m.Status, m.Error)
	}
	if status(t, l, id).Status != "failed" {
		t.Fatal(status(t, l, id).Status)
	}
	enqueue(t, l, id)
	if m := merged(); m.Status != "done" {
		t.Fatal(m.Error)
	}
	// part 2's latest job failed, although an older file exists
	os.WriteFile(filepath.Join(dir, "fail2"), nil, 0o644)
	enqueue(t, l, id, 2)
	merged()
	enqueue(t, l, id, 1)
	if m := merged(); m.Status != "failed" || !strings.Contains(m.Error, "part 2") {
		t.Fatal(m.Status, m.Error)
	}
	// done, but the file is gone
	os.Remove(filepath.Join(dir, "fail2"))
	enqueue(t, l, id, 2)
	merged()
	os.Remove(filepath.Join(dir, "parts", "02.mp4"))
	enqueue(t, l, id, 1)
	if m := merged(); m.Status != "failed" || !strings.Contains(m.Error, "part 2") {
		t.Fatal(m.Status, m.Error)
	}
	// a part that is a link out of PRODUCTIONS_DIR is not read
	outside := filepath.Join(t.TempDir(), "01.mp4")
	os.Rename(filepath.Join(dir, "parts", "01.mp4"), outside)
	os.Symlink(outside, filepath.Join(dir, "parts", "01.mp4"))
	enqueue(t, l, id, 2)
	if m := merged(); m.Status != "failed" || !strings.Contains(m.Error, "part 1") {
		t.Fatal(m.Status, m.Error)
	}
}

// Rule 5: -c copy needs matching streams.
func TestMergeRejectsMismatch(t *testing.T) {
	needFFmpeg(t)
	l := testLib(t)
	fastWorker(t)
	root := productionsRoot(t)
	startWorker(t, l)
	for name, c := range map[string]struct{ file, value, want string }{
		"width":  {"size2", "128x64", "width"},
		"height": {"size2", "64x128", "height"},
		"rate":   {"rate2", "25", "frame rate"},
		"hz":     {"hz2", "22050", "sample rate"},
		"audio":  {"noaudio2", "", "audio"},
		// three 1 s parts joined to 11.6 s when only the timescale differed
		"timescale": {"ts2", "90000", "time base"},
		"pixels":    {"pix2", "yuvj444p", "pixel format"},
	} {
		dir := partProject(t, root, name, clip)
		if name == "pixels" { // mpeg4 has one pixel format, mjpeg has several
			os.WriteFile(filepath.Join(dir, "codec1"), []byte("mjpeg"), 0o644)
			os.WriteFile(filepath.Join(dir, "codec2"), []byte("mjpeg"), 0o644)
			os.WriteFile(filepath.Join(dir, "pix1"), []byte("yuvj420p"), 0o644)
		}
		os.WriteFile(filepath.Join(dir, c.file), []byte(c.value), 0o644)
		id := approvedParts(t, l, name, 2)
		enqueue(t, l, id)
		js := settled(t, l, id)
		m := js[len(js)-1]
		if m.Status != "failed" || !strings.Contains(m.Error, "part 2") || !strings.Contains(m.Error, c.want) {
			t.Error(name, m.Status, m.Error)
		}
		if status(t, l, id).OutputPath != "" {
			t.Error(name, "output set")
		}
	}
}

// Rule 4: parts/ and the part file must not leave PRODUCTIONS_DIR.
func TestPartsConfined(t *testing.T) {
	l := testLib(t)
	fastWorker(t)
	root := productionsRoot(t)
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "01.mp4"), []byte("mine"), 0o644)
	dir := partProject(t, root, "a", "echo v > $1.mp4; touch ran")
	if err := os.Symlink(outside, filepath.Join(dir, "parts")); err != nil {
		t.Fatal(err)
	}
	// a script that "writes" its output as a link must not get the link's target moved
	linked := partProject(t, root, "b", "echo keep > other.mp4; ln -s other.mp4 $1.mp4")
	a, b := approvedParts(t, l, "a", 1), approvedParts(t, l, "b", 1)
	enqueue(t, l, a)
	enqueue(t, l, b)
	startWorker(t, l)
	for _, id := range []int64{a, b} {
		if s := labels(settled(t, l, id)); s != "part 1:failed, merge:cancelled" {
			t.Fatal(s)
		}
	}
	if readFile(filepath.Join(outside, "01.mp4")) != "mine" || readFile(filepath.Join(linked, "other.mp4")) != "keep" {
		t.Fatal("a file outside the part was touched")
	}
}

// Rule 4: two digits, three for part 100.
func TestPartFileName(t *testing.T) {
	l := testLib(t)
	fastWorker(t)
	root := productionsRoot(t)
	dir := partProject(t, root, "a", "echo v > $1.mp4")
	id := approvedParts(t, l, "a", 100)
	enqueue(t, l, id, 7, 100)
	startWorker(t, l)
	settled(t, l, id)
	for _, f := range []string{"07.mp4", "100.mp4"} {
		if readFile(filepath.Join(dir, "parts", f)) != "v" {
			t.Error("missing", f)
		}
	}
}

// Rules 7 and 11: the merge waits for its parts, whatever its priority, and survives a restart once.
func TestMergeAfterPartsAndRestart(t *testing.T) {
	needFFmpeg(t)
	l := testLib(t)
	ctx := context.Background()
	fastWorker(t)
	root := productionsRoot(t)
	dir := partProject(t, root, "a", `echo $2 >> order.txt
`+clip)
	id := approvedParts(t, l, "a", 2)
	enqueue(t, l, id)
	if _, err := l.pool.Exec(ctx, "UPDATE render_jobs SET priority = 9 WHERE kind = 'merge'"); err != nil {
		t.Fatal(err)
	}
	stop := startWorker(t, l)
	if s := labels(settled(t, l, id)); s != "part 1:done, part 2:done, merge:done" {
		t.Fatal(s, jobs(t, l, id)[2].Error)
	}
	stop()
	// the server died while merging: the job is still 'running'
	if _, err := l.pool.Exec(ctx, `UPDATE render_jobs SET status = 'running', finished_at = NULL WHERE kind = 'merge';
		UPDATE productions SET status = 'rendering'`); err != nil {
		t.Fatal(err)
	}
	startWorker(t, l)
	if s := labels(settled(t, l, id)); s != "part 1:done, part 2:done, merge:done" {
		t.Fatal(s)
	}
	if readFile(filepath.Join(dir, "order.txt")) != "1\n2" || status(t, l, id).Status != "rendered" {
		t.Fatal("parts ran again, or not rendered: ", status(t, l, id).Status)
	}
}

// Rule 10.
func TestQueuedJobOfDraftIsCancelled(t *testing.T) {
	l := testLib(t)
	fastWorker(t)
	root := productionsRoot(t)
	dir := partProject(t, root, "a", "touch ran; echo v > $1.mp4")
	id := approvedParts(t, l, "a", 2)
	enqueue(t, l, id)
	setStatus(t, l, id, "draft")
	startWorker(t, l)
	if s := labels(settled(t, l, id)); s != "part 1:cancelled, part 2:cancelled, merge:cancelled" {
		t.Fatal(s)
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); err == nil || status(t, l, id).Status != "draft" {
		t.Fatal("ran, or status changed: ", status(t, l, id).Status)
	}
}

// Rule 10: 'rendering' for as long as the started batch has work left.
func TestRenderingUntilBatchEnds(t *testing.T) {
	l := testLib(t)
	fastWorker(t)
	root := productionsRoot(t)
	dir := partProject(t, root, "a", "while [ ! -f go$2 ]; do sleep 0.02; done; [ $2 = 1 ] && exit 3; echo v > $1.mp4")
	id := approvedParts(t, l, "a", 2)
	enqueue(t, l, id)
	startWorker(t, l)
	// cancelling a queued job of a started batch leaves it rendering
	eventually(t, "part 1 to start", func() bool { return strings.Contains(labels(jobs(t, l, id)), "part 1:running") })
	if _, err := l.CancelRender(context.Background(), jobs(t, l, id)[2].ID); err != nil {
		t.Fatal(err)
	}
	if s := status(t, l, id).Status; s != "rendering" {
		t.Fatal("after cancelling the merge, with work left: ", s)
	}
	os.WriteFile(filepath.Join(dir, "go1"), nil, 0o644)
	eventually(t, "part 2 to start", func() bool { return strings.Contains(labels(jobs(t, l, id)), "part 2:running") })
	if s := status(t, l, id).Status; s != "rendering" {
		t.Fatal("after a failed part, with work left: ", s)
	}
	os.WriteFile(filepath.Join(dir, "go2"), nil, 0o644)
	settled(t, l, id)
	if s := status(t, l, id).Status; s != "failed" {
		t.Fatal(s)
	}
}
