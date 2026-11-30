package main

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type addIn struct {
	URL      string `json:"url,omitempty" jsonschema:"video URL, downloaded with yt-dlp (can take minutes)"`
	FilePath string `json:"file_path,omitempty" jsonschema:"absolute local file path, copied into library/"`
	Title    string `json:"title,omitempty"`
	Kind     string `json:"kind,omitempty" jsonschema:"for url only: video (default), audio or image"`
}
type listIn struct {
	Query    string `json:"query,omitempty" jsonschema:"words in title, description or tags; substring match too"`
	Status   string `json:"status,omitempty" jsonschema:"pending or approved; empty for both"`
	Kind     string `json:"kind,omitempty" jsonschema:"video, audio or image; empty for all"`
	Archived bool   `json:"archived,omitempty" jsonschema:"true lists only archived assets"`
	Limit    int    `json:"limit,omitempty" jsonschema:"page size, default 50, max 200"`
	Offset   int    `json:"offset,omitempty" jsonschema:"skip this many results (pagination)"`
}
type idIn struct {
	ID int64 `json:"id"`
}
type updateIn struct {
	ID          int64     `json:"id"`
	Title       *string   `json:"title,omitempty"`
	Description *string   `json:"description,omitempty" jsonschema:"what the footage shows: subjects, setting, motion, mood"`
	Tags        *[]string `json:"tags,omitempty"`
	Status      *string   `json:"status,omitempty" jsonschema:"pending or approved; approved needs a description"`
	Archived    *bool     `json:"archived,omitempty" jsonschema:"true archives, false restores"`
}
type listOut struct {
	Assets []Asset `json:"assets"`
	Total  int     `json:"total"`
}
type archiveOut struct {
	Archived int64 `json:"archived"`
}

type addLearningIn struct {
	Source      string `json:"source" jsonschema:"social_media, competitor or content_type (a content format such as narrated video, with its structure and variants)"`
	Title       string `json:"title"`
	Summary     string `json:"summary,omitempty" jsonschema:"plain text, max 1000 chars; this is all the list cards show"`
	Description string `json:"description,omitempty" jsonschema:"full detail as HTML (headings, lists, links, bold...); sanitized on save"`
}
type listLearningsIn struct {
	Source   string `json:"source,omitempty" jsonschema:"social_media, competitor or content_type; empty for all"`
	Query    string `json:"query,omitempty" jsonschema:"substring of title, summary or description text"`
	Archived bool   `json:"archived,omitempty" jsonschema:"true lists only archived learnings"`
	Limit    int    `json:"limit,omitempty"`
	Offset   int    `json:"offset,omitempty"`
}
type updateLearningIn struct {
	ID                int64   `json:"id"`
	Title             *string `json:"title,omitempty"`
	Summary           *string `json:"summary,omitempty" jsonschema:"plain text, max 1000 chars"`
	Description       *string `json:"description,omitempty" jsonschema:"HTML; sanitized on save"`
	Archived          *bool   `json:"archived,omitempty" jsonschema:"true archives, false restores"`
	StoryboardAssetID *int64  `json:"storyboard_asset_id,omitempty" jsonschema:"id of an image asset shown by the Storyboard button; 0 clears"`
}
type listLearningsOut struct {
	Learnings []Learning `json:"learnings"`
	Total     int        `json:"total"`
}

type addActorIn struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty" jsonschema:"plain text, max 1000 chars"`
	Tags        []string `json:"tags,omitempty" jsonschema:"free labels, e.g. cat, meme, green-screen; lowercased"`
	Media       []int64  `json:"media,omitempty" jsonschema:"ids of library assets (kind image or video); first is the cover"`
}
type listActorsIn struct {
	Query    string `json:"query,omitempty" jsonschema:"substring of name, description or a tag"`
	Archived bool   `json:"archived,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Offset   int    `json:"offset,omitempty"`
}
type updateActorIn struct {
	ID          int64     `json:"id"`
	Name        *string   `json:"name,omitempty"`
	Description *string   `json:"description,omitempty"`
	Tags        *[]string `json:"tags,omitempty" jsonschema:"replaces all tags"`
	Media       *[]int64  `json:"media,omitempty" jsonschema:"replaces the whole media list"`
	Archived    *bool     `json:"archived,omitempty" jsonschema:"true archives, false restores"`
}
type listActorsOut struct {
	Actors []Actor `json:"actors"`
	Total  int     `json:"total"`
}

type addContentIn struct {
	ContentTypeID int64            `json:"content_type_id" jsonschema:"id of a learning with source content_type"`
	Fields        map[string]any   `json:"fields" jsonschema:"video attributes; title is required"`
	Beats         []map[string]any `json:"beats,omitempty" jsonschema:"scene-by-scene breakdown, in order"`
}
type listContentsIn struct {
	ContentTypeID int64  `json:"content_type_id,omitempty" jsonschema:"only contents of this content type"`
	Query         string `json:"query,omitempty" jsonschema:"substring of title, channel, premise, hook, transcript, variant or tag"`
	Archived      bool   `json:"archived,omitempty"`
	Limit         int    `json:"limit,omitempty"`
	Offset        int    `json:"offset,omitempty"`
}
type updateContentIn struct {
	ID       int64             `json:"id"`
	Fields   map[string]any    `json:"fields,omitempty" jsonschema:"only the attributes to change; null clears one; content_type_id moves it to another type"`
	Beats    *[]map[string]any `json:"beats,omitempty" jsonschema:"replaces the whole beat list"`
	Archived *bool             `json:"archived,omitempty" jsonschema:"true archives, false restores"`
}
type listContentsOut struct {
	Contents []map[string]any `json:"contents"`
	Total    int              `json:"total"`
}

type listCopiesIn struct {
	Query    string `json:"query,omitempty" jsonschema:"substring of the copy or source title"`
	Status   string `json:"status,omitempty" jsonschema:"draft, ready or produced; empty for all"`
	Archived bool   `json:"archived,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Offset   int    `json:"offset,omitempty"`
}
type updateCopyIn struct {
	ID int64 `json:"id"`
	CopyUpdate
}
type listCopiesOut struct {
	Copies []map[string]any `json:"copies"`
	Total  int              `json:"total"`
}

// RunMCP serves the library CRUD over stdio. The agent drives it on the user's instruction.
func RunMCP(ctx context.Context, lib *Library) error {
	s := mcp.NewServer(&mcp.Implementation{Name: "reelbot", Version: "2.0"}, nil)

	mcp.AddTool(s, &mcp.Tool{Name: "add_asset",
		Description: "Add a raw video, audio or image file to the library as status=pending. Give exactly one of url or file_path. For file_path the kind comes from the extension. For url, set kind (video default; audio extracts mp3 with yt-dlp; image needs a direct image link). Duplicates are rejected."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in addIn) (*mcp.CallToolResult, Asset, error) {
			if (in.URL == "") == (in.FilePath == "") {
				return nil, Asset{}, bad("give exactly one of url or file_path")
			}
			if in.URL != "" {
				v, err := lib.AddURL(ctx, in.URL, in.Title, in.Kind)
				return nil, v, err
			}
			v, err := lib.AddFile(ctx, in.FilePath, in.Title, "", false)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "list_assets",
		Description: "Search assets by words in title, description and tags. Newest first. Retry with synonyms when nothing matches."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, listOut, error) {
			vs, total, err := lib.List(ctx, in.Query, in.Status, in.Kind, in.Archived, in.Limit, in.Offset)
			return nil, listOut{vs, total}, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "get_asset", Description: "One asset row by id."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, Asset, error) {
			v, err := lib.Get(ctx, in.ID)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "update_asset",
		Description: "Update only the fields passed. status=approved needs a non-empty description. Describe what the file shows or sounds like so it can be found later."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, Asset, error) {
			v, err := lib.Update(ctx, in.ID, UpdateInput{in.Title, in.Description, in.Tags, in.Status, in.Archived})
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "archive_asset", Description: "Archive an asset: hidden from lists, row and file kept. Restore with update_asset archived=false. List archived ones with list_assets archived=true."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, archiveOut, error) {
			return nil, archiveOut{in.ID}, lib.Archive(ctx, in.ID)
		})

	mcp.AddTool(s, &mcp.Tool{Name: "add_learning",
		Description: "Add a learning (a note on what works) from source social_media, competitor or content_type. summary is short plain text shown on cards; description is the full HTML detail."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in addLearningIn) (*mcp.CallToolResult, Learning, error) {
			v, err := lib.AddLearning(ctx, in.Source, in.Title, in.Summary, in.Description)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "list_learnings", Description: "List or search learnings, newest first, paginated with limit and offset."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in listLearningsIn) (*mcp.CallToolResult, listLearningsOut, error) {
			vs, total, err := lib.ListLearnings(ctx, in.Source, in.Query, in.Archived, in.Limit, in.Offset)
			return nil, listLearningsOut{vs, total}, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "get_learning", Description: "One learning by id."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, Learning, error) {
			v, err := lib.GetLearning(ctx, in.ID)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "update_learning", Description: "Update only the fields passed."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in updateLearningIn) (*mcp.CallToolResult, Learning, error) {
			v, err := lib.UpdateLearning(ctx, in.ID, LearningUpdate{in.Title, in.Summary, in.Description, in.Archived, in.StoryboardAssetID})
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "archive_learning", Description: "Archive a learning: hidden from lists, row kept. Restore with update_learning archived=false."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, archiveOut, error) {
			return nil, archiveOut{in.ID}, lib.ArchiveLearning(ctx, in.ID)
		})

	mcp.AddTool(s, &mcp.Tool{Name: "add_actor",
		Description: "Add an actor (a named person or character) with reference media: ids of existing library assets of kind image or video. Add the files with add_asset first."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in addActorIn) (*mcp.CallToolResult, Actor, error) {
			v, err := lib.AddActor(ctx, in.Name, in.Description, in.Tags, in.Media)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "list_actors", Description: "List or search actors, newest first, paginated with limit and offset."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in listActorsIn) (*mcp.CallToolResult, listActorsOut, error) {
			vs, total, err := lib.ListActors(ctx, in.Query, in.Archived, in.Limit, in.Offset)
			return nil, listActorsOut{vs, total}, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "get_actor", Description: "One actor by id, with its media."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, Actor, error) {
			v, err := lib.GetActor(ctx, in.ID)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "update_actor", Description: "Update only the fields passed. media replaces the whole list."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in updateActorIn) (*mcp.CallToolResult, Actor, error) {
			v, err := lib.UpdateActor(ctx, in.ID, ActorUpdate{in.Name, in.Description, in.Tags, in.Media, in.Archived})
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "archive_actor", Description: "Archive an actor: hidden from lists, row and media links kept. Restore with update_actor archived=false."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, archiveOut, error) {
			return nil, archiveOut{in.ID}, lib.ArchiveActor(ctx, in.ID)
		})

	mcp.AddTool(s, &mcp.Tool{Name: "add_content",
		Description: "Add a source video to a content type with every attribute you can measure or judge. A URL already stored is rejected with the existing id. Leave unknown attributes out, never guess. fields: " + contentFieldHelp(contentSpecs) + ". Each beat: " + contentFieldHelp(beatSpecs) + "."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in addContentIn) (*mcp.CallToolResult, map[string]any, error) {
			if in.Fields == nil {
				in.Fields = map[string]any{}
			}
			v, err := lib.AddContent(ctx, in.ContentTypeID, in.Fields, in.Beats)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "list_contents", Description: "List or search source videos, newest first, optionally of one content type. Summaries only; use get_content for the transcript and beats. Use before adding a video to check it is not already stored."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in listContentsIn) (*mcp.CallToolResult, listContentsOut, error) {
			vs, total, err := lib.ListContents(ctx, in.ContentTypeID, in.Query, in.Archived, in.Limit, in.Offset)
			return nil, listContentsOut{vs, total}, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "get_content", Description: "One source video with all attributes and its beats."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, map[string]any, error) {
			v, err := lib.GetContent(ctx, in.ID)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "update_content", Description: "Update only the attributes passed in fields. beats replaces the whole beat list."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in updateContentIn) (*mcp.CallToolResult, map[string]any, error) {
			if in.Fields == nil {
				in.Fields = map[string]any{}
			}
			v, err := lib.UpdateContent(ctx, in.ID, in.Fields, in.Beats, in.Archived)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "archive_content", Description: "Archive a source video: hidden from lists, row and beats kept. Restore with update_content archived=false."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, archiveOut, error) {
			return nil, archiveOut{in.ID}, lib.ArchiveContent(ctx, in.ID)
		})

	mcp.AddTool(s, &mcp.Tool{Name: "add_copy",
		Description: "Start a copy: remake a stored source video (content_id, or its url) with the story 100% the same (beats, timing, captions stay locked to the source) but other actors and other backgrounds. Roles are seeded from the source characters and one copy beat per source beat. Then fill actors per role and backgrounds per beat with update_copy."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in CopyAdd) (*mcp.CallToolResult, map[string]any, error) {
			v, err := lib.AddCopy(ctx, in)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "list_copies", Description: "List copies, newest first, with how many roles have an actor and how many beats have a new background."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in listCopiesIn) (*mcp.CallToolResult, listCopiesOut, error) {
			vs, total, err := lib.ListCopies(ctx, in.Query, in.Status, in.Archived, in.Limit, in.Offset)
			return nil, listCopiesOut{vs, total}, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "get_copy", Description: "One copy with the full source breakdown (every attribute and beat detail) next to the replacement actors and backgrounds."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, map[string]any, error) {
			v, err := lib.GetCopy(ctx, in.ID)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "update_copy", Description: "Update only the fields passed. roles sets the actor of a role by role name (actor_id of an existing actor, 0 clears). beats sets the new background per beat position."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in updateCopyIn) (*mcp.CallToolResult, map[string]any, error) {
			v, err := lib.UpdateCopy(ctx, in.ID, in.CopyUpdate)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "archive_copy", Description: "Archive a copy: hidden from lists, rows kept. Restore with update_copy archived=false."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, archiveOut, error) {
			return nil, archiveOut{in.ID}, lib.ArchiveCopy(ctx, in.ID)
		})

	return s.Run(ctx, &mcp.StdioTransport{})
}
