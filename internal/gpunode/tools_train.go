package gpunode

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
)

// decodeArgs refuses unknown fields, so nothing a caller adds is silently ignored or passed on.
func decodeArgs(args json.RawMessage, v any) error {
	d := json.NewDecoder(bytes.NewReader(args))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return errors.New("invalid arguments: " + err.Error())
	}
	return nil
}

func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}
func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

// mgrTool wraps a tool body that needs the manager and decoded arguments of type A.
func mgrTool[A any](fn func(s *Server, id Identity, a A) (any, error)) func(*Server, *http.Request, Identity, json.RawMessage) map[string]any {
	return func(s *Server, _ *http.Request, id Identity, raw json.RawMessage) map[string]any {
		if s.mgr == nil {
			return toolError("training is not enabled on this node")
		}
		var a A
		if err := decodeArgs(raw, &a); err != nil {
			return toolError(err.Error())
		}
		out, err := fn(s, id, a)
		if err != nil {
			return toolError(err.Error())
		}
		return toolJSON(out)
	}
}

type noArgs struct{}

type idArgs struct {
	ID string `json:"id"`
}

type logArgs struct {
	ID    string `json:"id"`
	Lines int    `json:"lines"`
}

var paramsSchema = map[string]any{
	"type": "object", "additionalProperties": false,
	"description": "recipe parameters; omitted ones take the recipe default",
	"properties": map[string]any{
		"size":       strProp("nano (default) or small"),
		"epochs":     intProp("1-300, default 20"),
		"batch":      intProp("1-32, default 4"),
		"accum":      intProp("gradient accumulation steps 1-32, default 4"),
		"resolution": intProp("0 = model default; else 192-1200, a multiple of 12 (nano) or 24 (small)"),
		"lr":         map[string]any{"type": "number", "description": "learning rate 1e-6 to 1e-2, default 1e-4"},
		"patience":   intProp("early-stopping patience in epochs 1-100, default 10"),
		"select_classes": map[string]any{"type": "array", "items": map[string]any{"type": "string"},
			"description": "classes of the dataset whose mean validation mask AP picks the checkpoint and drives early stopping; default all classes. Needs recipe version 3"},
	},
}

var trainTools = []tool{
	{
		Name:        "recipe_list",
		Description: "The fixed training recipes this node runs, with what each expects. Jobs cannot run anything else.",
		InputSchema: object(map[string]any{}),
		run: mgrTool(func(_ *Server, _ Identity, _ noArgs) (any, error) {
			return map[string]any{"recipes": recipes}, nil
		}),
	},
	{
		Name: "dataset_upload",
		Description: "Upload a dataset zip in chunks of at most 700 KB (base64). Send offset 0 first, then each next offset; " +
			"the last chunk sets done=true and the zip is unpacked and checked (COCO: train/ and valid/ each with _annotations.coco.json). " +
			"If a call fails, the error says how many bytes the server has; resume from there.",
		InputSchema: object(map[string]any{
			"name":        strProp("dataset name, 1-40 of a-z 0-9 . _ -"),
			"offset":      intProp("byte offset of this chunk in the zip"),
			"data_base64": strProp("the chunk, standard base64"),
			"done":        boolProp("true on the last chunk"),
		}, "name", "offset", "data_base64"),
		run: mgrTool(func(s *Server, id Identity, a struct {
			Name   string `json:"name"`
			Offset int64  `json:"offset"`
			Data   string `json:"data_base64"`
			Done   bool   `json:"done"`
		}) (any, error) {
			b, err := base64.StdEncoding.DecodeString(a.Data)
			if err != nil {
				return nil, errors.New("data_base64 is not standard base64")
			}
			return s.mgr.UploadChunk(id, a.Name, a.Offset, b, a.Done)
		}),
	},
	{
		Name: "dataset_register",
		Description: "Admin: register a COCO dataset directory that is already on this box (train/ and valid/ each with " +
			"_annotations.coco.json) as one of your datasets, without copying it. The path must lie inside a --dataset-root " +
			"after symlinks are resolved. Jobs mount it read-only; dataset_delete only unregisters it. Users cannot see or use it.",
		InputSchema: object(map[string]any{
			"name": strProp("dataset name, 1-40 of a-z 0-9 . _ -"),
			"path": strProp("absolute path of the dataset directory on the box"),
		}, "name", "path"),
		adminOnly: true,
		run: mgrTool(func(s *Server, id Identity, a struct {
			Name string `json:"name"`
			Path string `json:"path"`
		}) (any, error) {
			return s.mgr.RegisterDataset(id, a.Name, a.Path)
		}),
	},
	{
		Name:        "dataset_list",
		Description: "Your datasets with image counts and classes (every user's for the admin).",
		InputSchema: object(map[string]any{}),
		run: mgrTool(func(s *Server, id Identity, _ noArgs) (any, error) {
			return map[string]any{"datasets": s.mgr.Datasets(id)}, nil
		}),
	},
	{
		Name:        "dataset_delete",
		Description: "Delete one of your datasets (not while a queued or running job uses it).",
		InputSchema: object(map[string]any{"name": strProp("dataset name")}, "name"),
		run: mgrTool(func(s *Server, id Identity, a struct {
			Name string `json:"name"`
		}) (any, error) {
			return map[string]any{"deleted": a.Name}, s.mgr.DeleteDataset(id, a.Name)
		}),
	},
	{
		Name: "train_submit",
		Description: "Queue a training job from a fixed recipe on one of your datasets. It starts when the VRAM it asks for is free. " +
			"GPU minutes up to max_minutes are held from your quota until it ends; only the time it ran is charged. " +
			"On success the output becomes the next version of the named model.",
		InputSchema: object(map[string]any{
			"recipe":         strProp("a recipe from recipe_list, e.g. rfdetr-seg"),
			"recipe_version": intProp("version from recipe_list; 0 or omitted = latest"),
			"dataset":        strProp("one of your datasets"),
			"model":          strProp("model name to register the result under"),
			"vram_mib":       intProp("VRAM to reserve; default the recipe's (4096 for rfdetr-seg). The job is held to it and stopped if the card overflows"),
			"max_minutes":    intProp("time limit 1-1440, default 60"),
			"base_model":     strProp("optional: fine-tune from one of your models"),
			"base_version":   intProp("version of base_model; 0 = latest"),
			"params":         paramsSchema,
		}, "recipe", "dataset", "model"),
		run: mgrTool(func(s *Server, id Identity, a TrainRequest) (any, error) {
			return s.mgr.SubmitTrain(id, a)
		}),
	},
	{
		Name:        "train_status",
		Description: "One job by id, or all your jobs newest first when id is empty (everyone's for the admin).",
		InputSchema: object(map[string]any{"id": strProp("job id (j-…); empty for the list")}),
		run: mgrTool(func(s *Server, id Identity, a idArgs) (any, error) {
			if a.ID == "" {
				return map[string]any{"jobs": s.mgr.Tasks(id, "train")}, nil
			}
			return s.mgr.Task(id, a.ID)
		}),
	},
	{
		Name:        "train_logs",
		Description: "The last lines of a job's output (default 100, at most 500).",
		InputSchema: object(map[string]any{"id": strProp("job id"), "lines": intProp("how many lines")}, "id"),
		run: mgrTool(func(s *Server, id Identity, a logArgs) (any, error) {
			log, err := s.mgr.Logs(id, a.ID, a.Lines)
			return map[string]any{"id": a.ID, "log": log}, err
		}),
	},
	{
		Name:        "train_cancel",
		Description: "Stop a queued or running job of yours (the admin may stop anyone's).",
		InputSchema: object(map[string]any{"id": strProp("job id")}, "id"),
		run: mgrTool(func(s *Server, id Identity, a idArgs) (any, error) {
			return map[string]any{"cancelled": a.ID}, s.mgr.Cancel(id, a.ID)
		}),
	},
	{
		Name:        "model_list",
		Description: "Your model versions with classes, validation metrics and AP per class (every user's for the admin).",
		InputSchema: object(map[string]any{"name": strProp("optional: only this model")}),
		run: mgrTool(func(s *Server, id Identity, a struct {
			Name string `json:"name"`
		}) (any, error) {
			return map[string]any{"models": s.mgr.Models(id, a.Name)}, nil
		}),
	},
	{
		Name: "deploy_create",
		Description: "Start a test endpoint for one of your model versions. It holds vram_mib while it runs and stops by itself after ttl_minutes " +
			"(charged as GPU minutes). When ready, POST one image (JPEG/PNG bytes, ?threshold=0.5) to predict_path on this host with your token; " +
			"each image counts against your image quota.",
		InputSchema: object(map[string]any{
			"model":       strProp("model name"),
			"version":     intProp("version; 0 = latest"),
			"vram_mib":    intProp("VRAM to reserve, default 2048"),
			"ttl_minutes": intProp("auto-stop after 1-480 minutes, default 60"),
		}, "model"),
		run: mgrTool(func(s *Server, id Identity, a DeployRequest) (any, error) {
			t, err := s.mgr.CreateDeploy(id, a)
			if err != nil {
				return nil, err
			}
			return map[string]any{"id": t.ID, "state": t.State, "model": t.Model, "version": t.ModelVersion,
				"predict_path": "/d/" + t.ID + "/predict"}, nil
		}),
	},
	{
		Name:        "deploy_list",
		Description: "Your deploys newest first, with state and ready flag (everyone's for the admin).",
		InputSchema: object(map[string]any{}),
		run: mgrTool(func(s *Server, id Identity, _ noArgs) (any, error) {
			return map[string]any{"deploys": s.mgr.Tasks(id, "deploy")}, nil
		}),
	},
	{
		Name:        "deploy_logs",
		Description: "The last lines of a deploy's output (default 100, at most 500).",
		InputSchema: object(map[string]any{"id": strProp("deploy id (d-…)"), "lines": intProp("how many lines")}, "id"),
		run: mgrTool(func(s *Server, id Identity, a logArgs) (any, error) {
			log, err := s.mgr.Logs(id, a.ID, a.Lines)
			return map[string]any{"id": a.ID, "log": log}, err
		}),
	},
	{
		Name:        "deploy_stop",
		Description: "Stop a deploy of yours (the admin may stop anyone's).",
		InputSchema: object(map[string]any{"id": strProp("deploy id")}, "id"),
		run: mgrTool(func(s *Server, id Identity, a idArgs) (any, error) {
			return map[string]any{"stopped": a.ID}, s.mgr.Cancel(id, a.ID)
		}),
	},
	{
		Name: "quota_set",
		Description: "Admin: raise or lower a user's quota. Omitted fields stay. gpu_minutes covers training and deploy time; " +
			"vram_mib caps what the user holds at once; images counts predictions. Lowering does not stop running work; user_pause does.",
		InputSchema: object(map[string]any{
			"user":        strProp("user id or name"),
			"gpu_minutes": intProp("total GPU minutes"),
			"vram_mib":    intProp("VRAM cap in MiB"),
			"images":      intProp("total prediction images"),
		}, "user"),
		adminOnly: true,
		run: mgrTool(func(s *Server, _ Identity, a struct {
			User       string `json:"user"`
			GPUMinutes *int   `json:"gpu_minutes"`
			VRAMMiB    *int   `json:"vram_mib"`
			Images     *int   `json:"images"`
		}) (any, error) {
			u, err := s.store.SetQuota(a.User, QuotaChange{GPUMinutes: a.GPUMinutes, VRAMMiB: a.VRAMMiB, Images: a.Images})
			if err != nil {
				return nil, err
			}
			return map[string]any{"user": u.Name, "id": u.ID, "quota": u.Quota, "usage": s.mgr.Usage(u.ID)}, nil
		}),
	},
	{
		Name:        "user_pause",
		Description: "Admin: pause a user (stops all their jobs and deploys and refuses new ones) or resume them.",
		InputSchema: object(map[string]any{"user": strProp("user id or name"), "paused": boolProp("true to pause, false to resume")}, "user", "paused"),
		adminOnly:   true,
		run: mgrTool(func(s *Server, _ Identity, a struct {
			User   string `json:"user"`
			Paused bool   `json:"paused"`
		}) (any, error) {
			return map[string]any{"user": a.User, "paused": a.Paused}, s.mgr.PauseUser(a.User, a.Paused)
		}),
	},
}
