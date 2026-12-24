package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// HTTP routes and MCP tools for productions (productions.go) and renders (render.go).

func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, v)
}

// postJSON decodes a JSON body, refusing unknown fields, and passes it to fn.
func postJSON[T any](w http.ResponseWriter, r *http.Request, fn func(T) (any, error)) {
	if !requireJSON(w, r) {
		return
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	dec.DisallowUnknownFields()
	var in T
	if dec.Decode(&in) != nil {
		fail(w, bad("invalid JSON body"))
		return
	}
	v, err := fn(in)
	reply(w, v, err)
}

func withID(fn func(http.ResponseWriter, *http.Request, int64)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if id, ok := idParam(w, r); ok {
			fn(w, r, id)
		}
	}
}

func productionRoutes(mux *http.ServeMux, lib *Library) {
	mux.HandleFunc("GET /voice-presets", func(w http.ResponseWriter, r *http.Request) {
		v, err := lib.ListVoicePresets(r.Context())
		reply(w, map[string]any{"voice_presets": v}, err)
	})
	mux.HandleFunc("POST /voice-presets", func(w http.ResponseWriter, r *http.Request) {
		postJSON(w, r, func(in VoicePreset) (any, error) { return lib.AddVoicePreset(r.Context(), in) })
	})
	mux.HandleFunc("GET /video-styles", func(w http.ResponseWriter, r *http.Request) {
		v, err := lib.ListVideoStyles(r.Context())
		reply(w, map[string]any{"video_styles": v}, err)
	})
	mux.HandleFunc("POST /video-styles", func(w http.ResponseWriter, r *http.Request) {
		postJSON(w, r, func(in VideoStyle) (any, error) { return lib.AddVideoStyle(r.Context(), in) })
	})
	mux.HandleFunc("GET /productions", func(w http.ResponseWriter, r *http.Request) {
		qs := r.URL.Query()
		limit, _ := strconv.Atoi(qs.Get("limit"))
		offset, _ := strconv.Atoi(qs.Get("offset"))
		items, total, err := lib.ListProductions(r.Context(), qs.Get("q"), qs.Get("status"), qs.Get("archived") == "1", limit, offset)
		reply(w, map[string]any{"productions": items, "total": total}, err)
	})
	mux.HandleFunc("POST /productions", func(w http.ResponseWriter, r *http.Request) {
		postJSON(w, r, func(in ProductionUpdate) (any, error) { return lib.AddProduction(r.Context(), in) })
	})
	mux.HandleFunc("GET /productions/{id}", withID(func(w http.ResponseWriter, r *http.Request, id int64) {
		v, err := lib.GetProduction(r.Context(), id)
		reply(w, v, err)
	}))
	mux.HandleFunc("PATCH /productions/{id}", withID(func(w http.ResponseWriter, r *http.Request, id int64) {
		postJSON(w, r, func(in ProductionUpdate) (any, error) { return lib.UpdateProduction(r.Context(), id, in) })
	}))
	mux.HandleFunc("DELETE /productions/{id}", withID(func(w http.ResponseWriter, r *http.Request, id int64) {
		reply(w, map[string]int64{"archived": id}, lib.ArchiveProduction(r.Context(), id))
	}))
	mux.HandleFunc("POST /productions/{id}/approve", withID(func(w http.ResponseWriter, r *http.Request, id int64) {
		postJSON(w, r, func(in approveIn) (any, error) { return lib.ApproveProduction(r.Context(), id, in.UpdatedAt) })
	}))
	mux.HandleFunc("POST /productions/{id}/render", withID(func(w http.ResponseWriter, r *http.Request, id int64) {
		var in renderIn
		if !optionalJSON(w, r, &in) {
			return
		}
		v, err := lib.EnqueueRender(r.Context(), id, in.Parts...)
		reply(w, v, err)
	}))
	mux.HandleFunc("GET /productions/{id}/video", serveMP4(lib.VideoPath))
	mux.HandleFunc("GET /renders/{id}/video", serveMP4(lib.RenderVideoPath))
	mux.HandleFunc("GET /renders", func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		filter := RenderFilter{Status: r.URL.Query().Get("status")}
		if raw := r.URL.Query().Get("production_id"); raw != "" {
			id, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || id < 1 {
				fail(w, bad("invalid production_id"))
				return
			}
			filter.Production = id
		}
		v, err := lib.ListRenders(r.Context(), limit, offset, filter)
		reply(w, map[string]any{"renders": v}, err)
	})
	for action, fn := range map[string]func(context.Context, int64) (RenderJob, error){
		"cancel": lib.CancelRender, "retry": lib.RetryRender, "top": lib.MoveRenderTop,
	} {
		mux.HandleFunc("POST /renders/{id}/"+action, withID(func(w http.ResponseWriter, r *http.Request, id int64) {
			v, err := fn(r.Context(), id)
			reply(w, v, err)
		}))
	}
	mux.HandleFunc("POST /productions/{id}/cancel-renders", withID(func(w http.ResponseWriter, r *http.Request, id int64) {
		v, err := lib.CancelProductionRenders(r.Context(), id)
		reply(w, map[string]any{"cancelled": v}, err)
	}))
}

type renderIn struct {
	Parts []int `json:"parts"`
}

// optionalJSON is postJSON's decoding for a route that also takes no body at all.
func optionalJSON(w http.ResponseWriter, r *http.Request, in any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err == nil && len(body) == 0 {
		return true
	}
	if !requireJSON(w, r) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err != nil || dec.Decode(in) != nil {
		fail(w, bad("invalid JSON body"))
		return false
	}
	return true
}

// serveMP4 serves the file find resolves for the id; find confines it to PRODUCTIONS_DIR.
func serveMP4(find func(context.Context, int64) (string, error)) http.HandlerFunc {
	return withID(func(w http.ResponseWriter, r *http.Request, id int64) {
		p, err := find(r.Context(), id)
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeFile(w, r, p)
	})
}

// approveIn carries the updated_at of the version the user looked at; a missing one never matches.
type approveIn struct {
	UpdatedAt time.Time `json:"updated_at"`
}

type voicePresetsOut struct {
	VoicePresets []VoicePreset `json:"voice_presets"`
}
type videoStylesOut struct {
	VideoStyles []VideoStyle `json:"video_styles"`
}
type listProductionsIn struct {
	Query    string `json:"query,omitempty" jsonschema:"substring of title or idea"`
	Status   string `json:"status,omitempty" jsonschema:"draft, review, approved, rendering, rendered or failed; empty for all"`
	Archived bool   `json:"archived,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Offset   int    `json:"offset,omitempty"`
}
type listProductionsOut struct {
	Productions []Production `json:"productions"`
	Total       int          `json:"total"`
}
type updateProductionIn struct {
	ID int64 `json:"id"`
	ProductionUpdate
}
type enqueueIn struct {
	ID    int64 `json:"id"`
	Parts []int `json:"parts,omitempty" jsonschema:"only with part_count above 0: the part numbers to render; empty for all"`
}
type listRendersIn struct {
	Status       string `json:"status,omitempty" jsonschema:"queued (listed in run order), running, done, failed or cancelled; empty for all, newest first"`
	ProductionID int64  `json:"production_id,omitempty" jsonschema:"only this production's jobs; 0 for all"`
	Limit        int    `json:"limit,omitempty"`
	Offset       int    `json:"offset,omitempty"`
}
type listRendersOut struct {
	Renders []RenderJob `json:"renders"`
}

// productionTools registers the agent side. There is deliberately no approve tool.
func productionTools(s *mcp.Server, lib *Library) {
	mcp.AddTool(s, &mcp.Tool{Name: "list_voice_presets", Description: "Narration voices to choose from."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, voicePresetsOut, error) {
			v, err := lib.ListVoicePresets(ctx)
			return nil, voicePresetsOut{v}, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "add_voice_preset", Description: "Save a narration voice. Names are unique."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in VoicePreset) (*mcp.CallToolResult, VoicePreset, error) {
			v, err := lib.AddVoicePreset(ctx, in)
			return nil, v, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "list_video_styles", Description: "Video styles: aspect, length, rendering skill, caption rules and default voice."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, videoStylesOut, error) {
			v, err := lib.ListVideoStyles(ctx)
			return nil, videoStylesOut{v}, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "add_video_style", Description: "Save a video style. Names are unique."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in VideoStyle) (*mcp.CallToolResult, VideoStyle, error) {
			v, err := lib.AddVideoStyle(ctx, in)
			return nil, v, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "add_production", Description: "Start a video in pre-production (status draft, or review when ready for the user). Only the user can approve it, in the dashboard."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in ProductionUpdate) (*mcp.CallToolResult, ProductionDetail, error) {
			v, err := lib.AddProduction(ctx, in)
			return nil, v, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "list_productions", Description: "List or search productions, newest first. Use get_production for style, voice and beats."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in listProductionsIn) (*mcp.CallToolResult, listProductionsOut, error) {
			v, total, err := lib.ListProductions(ctx, in.Query, in.Status, in.Archived, in.Limit, in.Offset)
			return nil, listProductionsOut{v, total}, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "get_production", Description: "One production with its style, the voice to use and every beat."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, ProductionDetail, error) {
			v, err := lib.GetProduction(ctx, in.ID)
			return nil, v, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "update_production", Description: "Update only the fields passed; beats replaces the whole list; archived=true archives. Changing beats, project_dir, voice, style or part_count drops an approval (back to draft). Refused while a render is queued or running."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in updateProductionIn) (*mcp.CallToolResult, ProductionDetail, error) {
			v, err := lib.UpdateProduction(ctx, in.ID, in.ProductionUpdate)
			return nil, v, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "enqueue_render", Description: "Queue the render of a production the user approved. part_count 0: runs PRODUCTIONS_DIR/<project_dir>/full.sh <name>, which must write <name>.mp4 there. part_count above 0: runs part.sh <name> <part> per part, then joins all parts with ffmpeg; returns the merge job. Needs `reelbot serve` running; one job at a time."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in enqueueIn) (*mcp.CallToolResult, RenderJob, error) {
			v, err := lib.EnqueueRender(ctx, in.ID, in.Parts...)
			return nil, v, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "list_renders", Description: "The render queue: every job with its production, kind (full, part, merge), batch and status (errors end with the script output)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in listRendersIn) (*mcp.CallToolResult, listRendersOut, error) {
			v, err := lib.ListRenders(ctx, in.Limit, in.Offset, RenderFilter{Status: in.Status, Production: in.ProductionID})
			return nil, listRendersOut{v}, err
		})
	for _, t := range []struct {
		name, about string
		fn          func(context.Context, int64) (RenderJob, error)
	}{
		{"cancel_render", "Cancel a queued or running render job by job id. Cancelling a part also cancels its batch's merge.", lib.CancelRender},
		{"retry_render", "Queue a failed or cancelled render job again (job id); a part gets a new merge. The production must still be approved.", lib.RetryRender},
		{"move_render_top", "Run the queued jobs of this job's batch before all other queued jobs.", lib.MoveRenderTop},
	} {
		mcp.AddTool(s, &mcp.Tool{Name: t.name, Description: t.about},
			func(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, RenderJob, error) {
				v, err := t.fn(ctx, in.ID)
				return nil, v, err
			})
	}
}
