package main

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// testLib opens TEST_DATABASE_URL with empty production tables. It refuses a database
// whose name has no "test" in it, because it truncates.
func testLib(t *testing.T) *Library {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	l, err := OpenLibrary(ctx, dsn, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.pool.Close)
	var db string
	if err := l.pool.QueryRow(ctx, "SELECT current_database()").Scan(&db); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(db, "test") {
		t.Fatalf("refusing to truncate database %q", db)
	}
	if _, err := l.pool.Exec(ctx, "TRUNCATE render_jobs, production_beats, productions, video_styles, voice_presets RESTART IDENTITY CASCADE"); err != nil {
		t.Fatal(err)
	}
	if err := initProductions(ctx, l); err != nil {
		t.Fatal(err)
	}
	return l
}

func ptr[T any](v T) *T { return &v }

func mustAdd(t *testing.T, l *Library, in ProductionUpdate) ProductionDetail {
	t.Helper()
	p, err := l.AddProduction(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func setStatus(t *testing.T, l *Library, id int64, status string) {
	t.Helper()
	// The worker's own transitions are tested in render_test.go; this only arranges their end states.
	if _, err := l.pool.Exec(context.Background(), "UPDATE productions SET status = $2 WHERE id = $1", id, status); err != nil {
		t.Fatal(err)
	}
}

func queueJob(t *testing.T, l *Library, id int64) {
	t.Helper()
	if _, err := l.pool.Exec(context.Background(), "INSERT INTO render_jobs (production_id) VALUES ($1)", id); err != nil {
		t.Fatal(err)
	}
}

// project makes PRODUCTIONS_DIR/<name>/full.sh with the given shell body.
func project(t *testing.T, root, name, body string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "full.sh"), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func productionsRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PRODUCTIONS_DIR", root)
	return root
}

func approved(t *testing.T, l *Library, dir string) int64 {
	t.Helper()
	p := mustAdd(t, l, ProductionUpdate{Title: ptr(dir), ProjectDir: &dir})
	if _, err := approve(l, p.ID); err != nil {
		t.Fatal(err)
	}
	return p.ID
}

func TestVoicePresetsAndStyles(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	// seeds are inserted only when the name is absent
	if _, err := l.pool.Exec(ctx, "UPDATE voice_presets SET notes = 'mine' WHERE name = 'Narrator'"); err != nil {
		t.Fatal(err)
	}
	if err := initProductions(ctx, l); err != nil {
		t.Fatal(err)
	}
	vs, err := l.ListVoicePresets(ctx)
	if err != nil || len(vs) != 2 {
		t.Fatalf("seeds: %v %v", vs, err)
	}
	if vs[1].Name != "Narrator" || vs[1].Notes != "mine" || vs[1].VoiceID != "af_heart" || vs[0].Name != "Narrator Male (Ryan)" {
		t.Fatalf("seed content: %+v", vs)
	}
	for _, bad := range []VoicePreset{{}, {Name: "Narrator"}, {Name: "x", Speed: 99}, {Name: "a\x00b"}} {
		if _, err := l.AddVoicePreset(ctx, bad); !isUserError(err) {
			t.Errorf("voice %+v: want user error, got %v", bad, err)
		}
	}
	st, err := l.AddVideoStyle(ctx, VideoStyle{Name: "Short", Aspect: "9:16", Seconds: 45, DefaultVoiceID: &vs[1].ID})
	if err != nil || st.ID == 0 {
		t.Fatal(st, err)
	}
	for _, bad := range []VideoStyle{{}, {Name: "Short"}, {Name: "x", Seconds: -1}, {Name: "y", DefaultVoiceID: ptr(int64(999))}} {
		if _, err := l.AddVideoStyle(ctx, bad); !isUserError(err) {
			t.Errorf("style %+v: want user error, got %v", bad, err)
		}
	}
	if ss, err := l.ListVideoStyles(ctx); err != nil || len(ss) != 1 {
		t.Fatal(ss, err)
	}
}

func isUserError(err error) bool {
	_, ok := err.(*UserError)
	return ok
}

func TestProductionCRUD(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	voices, _ := l.ListVoicePresets(ctx)
	st, err := l.AddVideoStyle(ctx, VideoStyle{Name: "Short", DefaultVoiceID: &voices[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	p := mustAdd(t, l, ProductionUpdate{Title: ptr(" Ants "), StyleID: &st.ID, Beats: &[]Beat{{Narration: "one", Seconds: 2}, {Narration: "two"}}})
	if p.Title != "Ants" || p.Status != "draft" || len(p.Beats) != 2 || p.Beats[1].Position != 1 {
		t.Fatalf("add: %+v", p)
	}
	if p.Style == nil || p.Voice == nil || p.Voice.ID != voices[1].ID {
		t.Fatalf("voice must fall back to the style default: %+v", p.Voice)
	}
	p, err = l.UpdateProduction(ctx, p.ID, ProductionUpdate{VoiceID: &voices[0].ID, Beats: &[]Beat{{Visual: "only"}}})
	if err != nil || p.Voice.ID != voices[0].ID || len(p.Beats) != 1 || p.Beats[0].Narration != "" {
		t.Fatalf("beats are replaced as a set: %+v %v", p, err)
	}
	if p, err = l.UpdateProduction(ctx, p.ID, ProductionUpdate{VoiceID: ptr(int64(0))}); err != nil || p.VoiceID != nil || p.Voice.ID != voices[1].ID {
		t.Fatalf("0 clears the voice: %+v %v", p, err)
	}
	for name, in := range map[string]ProductionUpdate{
		"no title":    {},
		"blank title": {Title: ptr(" ")},
		"bad style":   {Title: ptr("a"), StyleID: ptr(int64(99))},
		"bad voice":   {Title: ptr("a"), VoiceID: ptr(int64(99))},
		"nul":         {Title: ptr("a\x00")},
		"nul in beat": {Title: ptr("a"), Beats: &[]Beat{{Sfx: "\x00"}}},
		"neg seconds": {Title: ptr("a"), Beats: &[]Beat{{Seconds: -1}}},
		"many beats":  {Title: ptr("a"), Beats: ptr(make([]Beat, 501))},
		"long idea":   {Title: ptr("a"), Idea: ptr(strings.Repeat("x", 20001))},
	} {
		if _, err := l.AddProduction(ctx, in); !isUserError(err) {
			t.Errorf("%s: want user error, got %v", name, err)
		}
	}
	items, total, err := l.ListProductions(ctx, "ant", "draft", false, 0, 0)
	if err != nil || total != 1 || len(items) != 1 {
		t.Fatal(items, total, err)
	}
	if _, _, err := l.ListProductions(ctx, "", "nope", false, 0, 0); !isUserError(err) {
		t.Fatal(err)
	}
	if err := l.ArchiveProduction(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, total, _ := l.ListProductions(ctx, "", "", false, 0, 0); total != 0 {
		t.Fatal("archived must be hidden")
	}
	if _, err := approve(l, p.ID); !isUserError(err) {
		t.Fatalf("archived must not be approvable: %v", err)
	}
	if p, err = l.UpdateProduction(ctx, p.ID, ProductionUpdate{Archived: ptr(false)}); err != nil || p.Archived {
		t.Fatal(p, err)
	}
	if err := l.ArchiveProduction(ctx, 999); !isUserError(err) {
		t.Fatal(err)
	}
	if _, err := l.GetProduction(ctx, 999); !isUserError(err) {
		t.Fatal(err)
	}
	if _, err := l.UpdateProduction(ctx, 999, ProductionUpdate{}); !isUserError(err) {
		t.Fatal(err)
	}
}

// Rule A.
func TestStatusOnlyApproveEndpointApproves(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	p := mustAdd(t, l, ProductionUpdate{Title: ptr("a")})
	for _, s := range []string{"approved", "rendering", "rendered", "failed", "nope"} {
		if _, err := l.UpdateProduction(ctx, p.ID, ProductionUpdate{Status: ptr(s)}); !isUserError(err) {
			t.Errorf("update status=%s: want user error, got %v", s, err)
		}
		if _, err := l.AddProduction(ctx, ProductionUpdate{Title: ptr("b"), Status: ptr(s)}); !isUserError(err) {
			t.Errorf("add status=%s: want user error, got %v", s, err)
		}
	}
	p, err := l.UpdateProduction(ctx, p.ID, ProductionUpdate{Status: ptr("review")})
	if err != nil || p.Status != "review" {
		t.Fatal(p.Status, err)
	}
	if p, err = approve(l, p.ID); err != nil || p.Status != "approved" {
		t.Fatal(p.Status, err)
	}
	for _, s := range []string{"rendered", "failed", "rendering"} {
		setStatus(t, l, p.ID, s)
		if _, err := approve(l, p.ID); !isUserError(err) {
			t.Errorf("approve from %s: %v", s, err)
		}
	}
	if _, err := approve(l, 999); !isUserError(err) {
		t.Fatal(err)
	}
}

// Rule B.
func TestContentChangeResetsApproval(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	voices, _ := l.ListVoicePresets(ctx)
	st, _ := l.AddVideoStyle(ctx, VideoStyle{Name: "s1"})
	p := mustAdd(t, l, ProductionUpdate{Title: ptr("a"), ProjectDir: ptr("one")})
	changes := map[string]ProductionUpdate{
		"beats":       {Beats: &[]Beat{{Narration: "new"}}},
		"project_dir": {ProjectDir: ptr("two")},
		"voice":       {VoiceID: &voices[0].ID},
		"style":       {StyleID: &st.ID},
	}
	names := []string{}
	for n := range changes {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, from := range []string{"approved", "rendered", "failed"} {
		for _, n := range names {
			if _, err := l.UpdateProduction(ctx, p.ID, ProductionUpdate{ProjectDir: ptr("one"), VoiceID: ptr(int64(0)), StyleID: ptr(int64(0))}); err != nil {
				t.Fatal(err)
			}
			setStatus(t, l, p.ID, from)
			got, err := l.UpdateProduction(ctx, p.ID, changes[n])
			if err != nil || got.Status != "draft" {
				t.Errorf("%s from %s: status %q err %v, want draft", n, from, got.Status, err)
			}
		}
		setStatus(t, l, p.ID, from)
		// same values and non-content fields keep the approval
		cur, _ := l.GetProduction(ctx, p.ID)
		same := cur.ProjectDir
		got, err := l.UpdateProduction(ctx, p.ID, ProductionUpdate{Title: ptr("t2"), Notes: ptr("n"), Idea: ptr("i"), ProjectDir: &same})
		if err != nil || got.Status != from {
			t.Errorf("title edit from %s: %q %v", from, got.Status, err)
		}
	}
}

// Rule B: no update while a job is queued or running.
func TestUpdateRefusedWhileRendering(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	p := mustAdd(t, l, ProductionUpdate{Title: ptr("a")})
	queueJob(t, l, p.ID)
	for _, state := range []string{"queued", "running"} {
		if _, err := l.pool.Exec(ctx, "UPDATE render_jobs SET status = $1", state); err != nil {
			t.Fatal(err)
		}
		if _, err := l.UpdateProduction(ctx, p.ID, ProductionUpdate{Title: ptr("b")}); !isUserError(err) {
			t.Errorf("update while %s: %v", state, err)
		}
		if err := l.ArchiveProduction(ctx, p.ID); !isUserError(err) {
			t.Errorf("archive while %s: %v", state, err)
		}
		if _, err := approve(l, p.ID); !isUserError(err) {
			t.Errorf("approve while %s: %v", state, err)
		}
	}
}

// Rule B: check and write are atomic. A job that appears while the update waits for the row lock is seen.
func TestUpdateWaitsForRowLock(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	p := mustAdd(t, l, ProductionUpdate{Title: ptr("a")})
	for name, op := range map[string]func() error{
		"update": func() error {
			_, err := l.UpdateProduction(ctx, p.ID, ProductionUpdate{Title: ptr("b")})
			return err
		},
		"approve": func() error { _, err := approve(l, p.ID); return err },
		"archive": func() error { return l.ArchiveProduction(ctx, p.ID) },
	} {
		tx, err := l.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, "SELECT 1 FROM productions WHERE id = $1 FOR UPDATE", p.ID); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- op() }()
		select {
		case err := <-done:
			t.Fatalf("%s did not wait for the row lock: %v", name, err)
		case <-time.After(300 * time.Millisecond):
		}
		if _, err := tx.Exec(ctx, "INSERT INTO render_jobs (production_id) VALUES ($1)", p.ID); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-done; !isUserError(err) {
			t.Errorf("%s after a job appeared: %v", name, err)
		}
		if _, err := l.pool.Exec(ctx, "DELETE FROM render_jobs"); err != nil {
			t.Fatal(err)
		}
	}
}

func call(t *testing.T, h http.Handler, method, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func testServer(l *Library) http.Handler {
	var dash fs.FS = fstest.MapFS{}
	return NewServer(l, dash)
}

func TestProductionHTTP(t *testing.T) {
	l := testLib(t)
	h := testServer(l)
	want := func(code int, method, path, body string) map[string]any {
		t.Helper()
		got, out := call(t, h, method, path, body)
		if got != code {
			t.Fatalf("%s %s %s: %d %v, want %d", method, path, body, got, out, code)
		}
		return out
	}
	want(200, "POST", "/voice-presets", `{"name":"v","language":"en"}`)
	want(200, "GET", "/voice-presets", "")
	want(200, "POST", "/video-styles", `{"name":"s"}`)
	want(200, "GET", "/video-styles", "")
	want(200, "POST", "/productions", `{"title":"a","beats":[{"narration":"x"}]}`)
	want(200, "GET", "/productions?status=draft", "")
	want(200, "GET", "/productions/1", "")
	want(404, "GET", "/productions/9", "")
	want(400, "GET", "/productions/99999999999999999999", "")
	want(400, "POST", "/productions", `{"title":["a"]}`)
	want(400, "POST", "/productions", `{"title":"a","output_path":"/etc/passwd"}`)
	want(400, "PATCH", "/productions/1", `{"status":"approved"}`)
	want(200, "PATCH", "/productions/1", `{"status":"review"}`)
	for _, path := range []string{"/voice-presets", "/video-styles", "/productions"} {
		req := httptest.NewRequest("POST", "http://127.0.0.1"+path, strings.NewReader(`{"name":"z","title":"z"}`))
		req.Header.Set("Content-Type", "text/plain")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 400 {
			t.Errorf("%s without JSON content type: %d", path, w.Code)
		}
	}
	req := httptest.NewRequest("POST", "http://127.0.0.1/productions/1/approve", nil)
	req.Header.Set("Origin", "http://evil.example")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("cross-origin approve: %d", w.Code)
	}
	// approval names the version the user saw; any later change, beats only included, refuses it
	seen := want(200, "GET", "/productions/1", "")["updated_at"].(string)
	want(200, "PATCH", "/productions/1", `{"beats":[{"narration":"changed"}]}`)
	want(400, "POST", "/productions/1/approve", `{"updated_at":"`+seen+`"}`)
	want(400, "POST", "/productions/1/approve", `{}`)
	want(400, "POST", "/productions/1/approve", `{"updated_at":"yesterday"}`)
	want(400, "POST", "/productions/1/approve", "")
	seen = want(200, "GET", "/productions/1", "")["updated_at"].(string)
	if out := want(200, "POST", "/productions/1/approve", `{"updated_at":"`+seen+`"}`); out["status"] != "approved" {
		t.Fatal(out)
	}
	want(200, "GET", "/renders", "")
	want(200, "DELETE", "/productions/1", "")
	want(404, "DELETE", "/productions/9", "")
}

func TestProductionMCP(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	if _, err := newMCPServer(l).Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tl := range tools.Tools {
		names[tl.Name] = true
		if strings.Contains(tl.Name, "approve") {
			t.Errorf("there must be no approve tool: %s", tl.Name)
		}
	}
	for _, n := range []string{"list_voice_presets", "add_voice_preset", "list_video_styles", "add_video_style", "add_production",
		"list_productions", "get_production", "update_production", "enqueue_render", "list_renders"} {
		if !names[n] {
			t.Errorf("missing tool %s", n)
		}
	}
	tool := func(name string, args map[string]any) (map[string]any, bool) {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		m, _ := res.StructuredContent.(map[string]any)
		if res.IsError {
			return map[string]any{"error": res.Content[0].(*mcp.TextContent).Text}, false
		}
		return m, true
	}
	ok := func(name string, args map[string]any) map[string]any {
		t.Helper()
		m, good := tool(name, args)
		if !good {
			t.Fatalf("%s: %v", name, m)
		}
		return m
	}
	ok("list_voice_presets", nil)
	ok("add_voice_preset", map[string]any{"name": "v3"})
	ok("add_video_style", map[string]any{"name": "s", "default_voice_id": 1})
	ok("list_video_styles", nil)
	ok("add_production", map[string]any{"title": "a", "style_id": 1, "beats": []any{map[string]any{"narration": "x"}}})
	got := ok("get_production", map[string]any{"id": 1})
	if got["style"] == nil || got["voice"] == nil || len(got["beats"].([]any)) != 1 {
		t.Fatalf("get_production must return style, voice and beats: %v", got)
	}
	ok("add_production", map[string]any{"title": "bare"})
	ok("get_production", map[string]any{"id": 2})
	ok("list_productions", nil)
	ok("list_renders", nil)
	if _, good := tool("update_production", map[string]any{"id": 1, "status": "approved"}); good {
		t.Fatal("MCP update must not approve")
	}
	ok("update_production", map[string]any{"id": 1, "status": "review"})
	if _, good := tool("enqueue_render", map[string]any{"id": 1}); good {
		t.Fatal("enqueue without approval")
	}
}
