package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// guard blocks DNS rebinding (Host must be a loopback name) and cross-site writes (CSRF).
// The service has no login, so any page the user visits must not be able to drive it.
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "127.0.0.1" && host != "localhost" && host != "[::1]" && host != "::1" {
			writeJSON(w, 403, map[string]string{"detail": "forbidden host"})
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				writeJSON(w, 403, map[string]string{"detail": "cross-site request blocked"})
				return
			}
			if o := r.Header.Get("Origin"); o != "" {
				if u, err := url.Parse(o); err != nil || u.Host != r.Host {
					writeJSON(w, 403, map[string]string{"detail": "cross-origin request blocked"})
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func requireJSON(w http.ResponseWriter, r *http.Request) bool {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		fail(w, bad("Content-Type must be application/json"))
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	var ue *UserError
	switch {
	case errors.As(err, &ue) && ue.NotFound:
		writeJSON(w, 404, map[string]string{"detail": ue.Msg})
	case errors.As(err, &ue):
		writeJSON(w, 400, map[string]string{"detail": ue.Msg})
	default:
		writeJSON(w, 500, map[string]string{"detail": err.Error()})
	}
}

func idParam(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		fail(w, bad("invalid id"))
		return 0, false
	}
	return id, true
}

// NewServer returns the HTTP handler: library JSON API plus the embedded dashboard. No auth (localhost only).
func NewServer(lib *Library, dash fs.FS) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, "OK") })

	mux.HandleFunc("GET /library", func(w http.ResponseWriter, r *http.Request) {
		qs := r.URL.Query()
		limit, _ := strconv.Atoi(qs.Get("limit"))
		offset, _ := strconv.Atoi(qs.Get("offset"))
		vs, total, err := lib.List(r.Context(), qs.Get("q"), qs.Get("status"), qs.Get("kind"), qs.Get("archived") == "1", limit, offset)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"assets": vs, "total": total})
	})
	mux.HandleFunc("GET /library/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := idParam(w, r); ok {
			if v, err := lib.Get(r.Context(), id); err != nil {
				fail(w, err)
			} else {
				writeJSON(w, 200, v)
			}
		}
	})
	mux.HandleFunc("POST /library/upload", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 10<<30)
		mr, err := r.MultipartReader()
		if err != nil {
			fail(w, bad("multipart form required"))
			return
		}
		var title, tmpPath, name string
		defer func() {
			if tmpPath != "" {
				os.Remove(tmpPath)
			}
		}()
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				fail(w, err)
				return
			}
			switch part.FormName() {
			case "title":
				b, _ := io.ReadAll(io.LimitReader(part, 1024))
				title = string(b)
			case "file":
				f, err := os.CreateTemp("", "reelbot-up-")
				if err != nil {
					fail(w, err)
					return
				}
				tmpPath, name = f.Name(), part.FileName()
				_, err = io.Copy(f, part)
				f.Close()
				if err != nil {
					fail(w, err)
					return
				}
			}
		}
		if tmpPath == "" {
			fail(w, bad("file is required"))
			return
		}
		if kindOf(name) == "" {
			fail(w, bad("unsupported file type (video, audio or image only)"))
			return
		}
		named := filepath.Join(filepath.Dir(tmpPath), safeName(name))
		if err := os.Rename(tmpPath, named); err == nil {
			tmpPath = named
		}
		v, err := lib.AddFile(r.Context(), tmpPath, title, "", false)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("POST /library/import", func(w http.ResponseWriter, r *http.Request) {
		if !requireJSON(w, r) {
			return
		}
		var body struct {
			URL, Title, Kind string
			AllowLowRes      bool `json:"allow_low_res"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			body.URL = ""
		}
		v, err := lib.AddURL(r.Context(), body.URL, body.Title, body.Kind, body.AllowLowRes)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("GET /downloads", func(w http.ResponseWriter, r *http.Request) {
		js, err := lib.ListDownloads(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"jobs": js})
	})
	mux.HandleFunc("POST /downloads", func(w http.ResponseWriter, r *http.Request) {
		if !requireJSON(w, r) {
			return
		}
		var body struct {
			URLs        []string `json:"urls"`
			Kind        string   `json:"kind"`
			AllowLowRes bool     `json:"allow_low_res"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			body.URLs = nil
		}
		js, err := lib.EnqueueDownloads(r.Context(), body.URLs, body.Kind, body.AllowLowRes)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"jobs": js})
	})
	mux.HandleFunc("POST /downloads/retry", func(w http.ResponseWriter, r *http.Request) {
		if err := lib.RetryFailedDownloads(r.Context()); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("DELETE /downloads", func(w http.ResponseWriter, r *http.Request) {
		if err := lib.ClearFinishedDownloads(r.Context()); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /channels", func(w http.ResponseWriter, r *http.Request) {
		if !requireJSON(w, r) {
			return
		}
		var body struct {
			URL         string `json:"url"`
			Limit       int    `json:"limit"`
			Kind        string `json:"kind"`
			AllowLowRes bool   `json:"allow_low_res"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			body.URL = ""
		}
		res, err := lib.ImportChannel(r.Context(), strings.TrimSpace(body.URL), body.Limit, body.Kind, body.AllowLowRes)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, res)
	})
	mux.HandleFunc("GET /intel", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		ms, _ := strconv.Atoi(q.Get("min_score"))
		lim, _ := strconv.Atoi(q.Get("limit"))
		off, _ := strconv.Atoi(q.Get("offset"))
		items, total, err := lib.ListIntel(r.Context(), IntelFilter{Query: q.Get("q"), Emotion: q.Get("emotion"), Analyzed: q.Get("analyzed"),
			Transcript: q.Get("transcript"), MinScore: ms, Limit: lim, Offset: off})
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"items": items, "total": total})
	})
	mux.HandleFunc("GET /intel/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := idParam(w, r)
		if !ok {
			return
		}
		v, err := lib.GetIntel(r.Context(), id)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("POST /intel/{id}/transcribe", func(w http.ResponseWriter, r *http.Request) {
		id, ok := idParam(w, r)
		if !ok {
			return
		}
		j, err := lib.EnqueueTranscribe(r.Context(), id)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, j)
	})
	mux.HandleFunc("GET /library/{id}/transcript", func(w http.ResponseWriter, r *http.Request) {
		id, ok := idParam(w, r)
		if !ok {
			return
		}
		body, ct, ext, err := lib.ExportTranscript(r.Context(), id, r.URL.Query().Get("format"))
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="transcript-%d.%s"`, id, ext))
		io.WriteString(w, body)
	})
	mux.HandleFunc("PATCH /library/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := idParam(w, r)
		if !ok {
			return
		}
		if !requireJSON(w, r) {
			return
		}
		var in UpdateInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(w, bad("invalid JSON body"))
			return
		}
		v, err := lib.Update(r.Context(), id, in)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("DELETE /library/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := idParam(w, r); ok {
			if err := lib.Archive(r.Context(), id); err != nil {
				fail(w, err)
			} else {
				writeJSON(w, 200, map[string]int64{"archived": id})
			}
		}
	})
	mux.HandleFunc("GET /library/{id}/file", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := idParam(w, r); ok {
			p, err := lib.FilePath(r.Context(), id)
			if err != nil {
				fail(w, err)
				return
			}
			// Stored files are untrusted: force a media type from the extension, no sniffing, sandboxed if opened directly.
			ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(p)))
			if !strings.HasPrefix(ct, "video/") && !strings.HasPrefix(ct, "audio/") && !strings.HasPrefix(ct, "image/") {
				ct = "application/octet-stream"
				w.Header().Set("Content-Disposition", "attachment")
			}
			w.Header().Set("Content-Type", ct)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Security-Policy", "sandbox")
			http.ServeFile(w, r, p)
		}
	})
	// copies: remake a stored source video with the story kept the same; only actors (per role) and backgrounds (per beat) change.
	mux.HandleFunc("GET /copies", func(w http.ResponseWriter, r *http.Request) {
		qs := r.URL.Query()
		limit, _ := strconv.Atoi(qs.Get("limit"))
		offset, _ := strconv.Atoi(qs.Get("offset"))
		items, total, err := lib.ListCopies(r.Context(), qs.Get("q"), qs.Get("status"), qs.Get("archived") == "1", limit, offset)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"copies": items, "total": total})
	})
	mux.HandleFunc("GET /copies/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := idParam(w, r); ok {
			if v, err := lib.GetCopy(r.Context(), id); err != nil {
				fail(w, err)
			} else {
				writeJSON(w, 200, v)
			}
		}
	})
	mux.HandleFunc("POST /copies", func(w http.ResponseWriter, r *http.Request) {
		if !requireJSON(w, r) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		var in CopyAdd
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			fail(w, bad("invalid JSON body"))
			return
		}
		v, err := lib.AddCopy(r.Context(), in)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("PATCH /copies/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := idParam(w, r)
		if !ok || !requireJSON(w, r) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		var in CopyUpdate
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			fail(w, bad("invalid JSON body"))
			return
		}
		v, err := lib.UpdateCopy(r.Context(), id, in)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("DELETE /copies/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := idParam(w, r); ok {
			if err := lib.ArchiveCopy(r.Context(), id); err != nil {
				fail(w, err)
			} else {
				writeJSON(w, 200, map[string]int64{"archived": id})
			}
		}
	})

	// contents: source videos of a content type, with every attribute and their beats.
	mux.HandleFunc("GET /contents", func(w http.ResponseWriter, r *http.Request) {
		qs := r.URL.Query()
		limit, _ := strconv.Atoi(qs.Get("limit"))
		offset, _ := strconv.Atoi(qs.Get("offset"))
		typeID, _ := strconv.ParseInt(qs.Get("content_type_id"), 10, 64)
		items, total, err := lib.ListContents(r.Context(), typeID, qs.Get("q"), qs.Get("archived") == "1", limit, offset)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"contents": items, "total": total})
	})
	mux.HandleFunc("GET /contents/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := idParam(w, r); ok {
			if v, err := lib.GetContent(r.Context(), id); err != nil {
				fail(w, err)
			} else {
				writeJSON(w, 200, v)
			}
		}
	})
	mux.HandleFunc("POST /contents", func(w http.ResponseWriter, r *http.Request) {
		if !requireJSON(w, r) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			fail(w, bad("invalid JSON body"))
			return
		}
		fields, beats, _, err := SplitContentBody(body)
		if err != nil {
			fail(w, err)
			return
		}
		typeID, isNum := fields["content_type_id"].(float64)
		if !isNum {
			fail(w, bad("content_type_id is required"))
			return
		}
		delete(fields, "content_type_id")
		var bl []map[string]any
		if beats != nil {
			bl = *beats
		}
		v, err := lib.AddContent(r.Context(), int64(typeID), fields, bl)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("PATCH /contents/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := idParam(w, r)
		if !ok || !requireJSON(w, r) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			fail(w, bad("invalid JSON body"))
			return
		}
		fields, beats, archived, err := SplitContentBody(body)
		if err != nil {
			fail(w, err)
			return
		}
		v, err := lib.UpdateContent(r.Context(), id, fields, beats, archived)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("DELETE /contents/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := idParam(w, r); ok {
			if err := lib.ArchiveContent(r.Context(), id); err != nil {
				fail(w, err)
			} else {
				writeJSON(w, 200, map[string]int64{"archived": id})
			}
		}
	})

	mux.HandleFunc("GET /learnings", func(w http.ResponseWriter, r *http.Request) {
		qs := r.URL.Query()
		limit, _ := strconv.Atoi(qs.Get("limit"))
		offset, _ := strconv.Atoi(qs.Get("offset"))
		items, total, err := lib.ListLearnings(r.Context(), qs.Get("source"), qs.Get("q"), qs.Get("archived") == "1", limit, offset)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"learnings": items, "total": total})
	})
	mux.HandleFunc("GET /learnings/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := idParam(w, r); ok {
			if v, err := lib.GetLearning(r.Context(), id); err != nil {
				fail(w, err)
			} else {
				writeJSON(w, 200, v)
			}
		}
	})
	mux.HandleFunc("POST /learnings", func(w http.ResponseWriter, r *http.Request) {
		if !requireJSON(w, r) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		var in struct{ Source, Title, Summary, Description string }
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			fail(w, bad("invalid JSON body"))
			return
		}
		v, err := lib.AddLearning(r.Context(), in.Source, in.Title, in.Summary, in.Description)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("PATCH /learnings/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := idParam(w, r)
		if !ok || !requireJSON(w, r) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		var in LearningUpdate
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			fail(w, bad("invalid JSON body"))
			return
		}
		v, err := lib.UpdateLearning(r.Context(), id, in)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("DELETE /learnings/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := idParam(w, r); ok {
			if err := lib.ArchiveLearning(r.Context(), id); err != nil {
				fail(w, err)
			} else {
				writeJSON(w, 200, map[string]int64{"archived": id})
			}
		}
	})
	mux.HandleFunc("GET /learning-contents", func(w http.ResponseWriter, r *http.Request) {
		qs := r.URL.Query()
		limit, _ := strconv.Atoi(qs.Get("limit"))
		offset, _ := strconv.Atoi(qs.Get("offset"))
		items, total, err := lib.ListLearningContents(r.Context(), qs.Get("q"), qs.Get("archived") == "1", limit, offset)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"learning_contents": items, "total": total})
	})
	mux.HandleFunc("GET /learning-contents/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := idParam(w, r); ok {
			if v, err := lib.GetLearningContent(r.Context(), id); err != nil {
				fail(w, err)
			} else {
				writeJSON(w, 200, v)
			}
		}
	})
	mux.HandleFunc("POST /learning-contents", func(w http.ResponseWriter, r *http.Request) {
		if !requireJSON(w, r) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		var in struct {
			URL, Title, Channel, Summary, Notes, Transcript string
			Tags                                            []string
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			fail(w, bad("invalid JSON body"))
			return
		}
		v, err := lib.AddLearningContent(r.Context(), in.URL, in.Title, in.Channel, in.Summary, in.Notes, in.Tags, in.Transcript)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("DELETE /learning-contents/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := idParam(w, r); ok {
			if err := lib.ArchiveLearningContent(r.Context(), id); err != nil {
				fail(w, err)
			} else {
				writeJSON(w, 200, map[string]int64{"archived": id})
			}
		}
	})
	mux.HandleFunc("GET /actors", func(w http.ResponseWriter, r *http.Request) {
		qs := r.URL.Query()
		limit, _ := strconv.Atoi(qs.Get("limit"))
		offset, _ := strconv.Atoi(qs.Get("offset"))
		items, total, err := lib.ListActors(r.Context(), qs.Get("q"), qs.Get("archived") == "1", limit, offset)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"actors": items, "total": total})
	})
	mux.HandleFunc("GET /actors/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := idParam(w, r); ok {
			if v, err := lib.GetActor(r.Context(), id); err != nil {
				fail(w, err)
			} else {
				writeJSON(w, 200, v)
			}
		}
	})
	mux.HandleFunc("POST /actors", func(w http.ResponseWriter, r *http.Request) {
		if !requireJSON(w, r) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var in struct {
			Name, Description string
			Tags              []string
			Media             []int64
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			fail(w, bad("invalid JSON body"))
			return
		}
		v, err := lib.AddActor(r.Context(), in.Name, in.Description, in.Tags, in.Media)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("PATCH /actors/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := idParam(w, r)
		if !ok || !requireJSON(w, r) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var in ActorUpdate
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			fail(w, bad("invalid JSON body"))
			return
		}
		v, err := lib.UpdateActor(r.Context(), id, in)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("DELETE /actors/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := idParam(w, r); ok {
			if err := lib.ArchiveActor(r.Context(), id); err != nil {
				fail(w, err)
			} else {
				writeJSON(w, 200, map[string]int64{"archived": id})
			}
		}
	})
	productionRoutes(mux, lib)
	mux.Handle("GET /", http.FileServerFS(dash))
	return guard(mux)
}
