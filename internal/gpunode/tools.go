package gpunode

import (
	"encoding/json"
	"net/http"
)

const instructions = "gpunode shares one GPU box. node_status shows the card; my_usage shows who you are and your licence. Training and deploy tools arrive in later versions."

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	adminOnly   bool
	run         func(s *Server, r *http.Request, id Identity, args json.RawMessage) map[string]any
}

func object(props map[string]any, required ...string) map[string]any {
	o := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		o["required"] = required
	}
	return o
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

var tools = []tool{
	{
		Name:        "node_status",
		Description: "The GPU's name, driver, total and used memory (MiB), load and temperature. Under WSL only the whole card's memory is known.",
		InputSchema: object(map[string]any{}),
		run: func(s *Server, r *http.Request, _ Identity, _ json.RawMessage) map[string]any {
			st, err := s.gpu.Status(r.Context())
			if err != nil {
				return toolError("cannot read the GPU: " + err.Error())
			}
			return toolJSON(map[string]any{"gpu": st})
		},
	},
	{
		Name:        "my_usage",
		Description: "Who this token belongs to, its role, and its licence caps and usage (no licence until one is activated).",
		InputSchema: object(map[string]any{}),
		run: func(_ *Server, _ *http.Request, id Identity, _ json.RawMessage) map[string]any {
			return toolJSON(map[string]any{"name": id.Name, "role": id.Role, "licence": nil})
		},
	},
	{
		Name:        "user_create",
		Description: "Admin: add a team member and return their gpu_ token. The token is shown only here; hand it over privately.",
		InputSchema: object(map[string]any{"name": strProp("1-40 of a-z 0-9 . _ -")}, "name"),
		adminOnly:   true,
		run: func(s *Server, _ *http.Request, _ Identity, args json.RawMessage) map[string]any {
			var a struct {
				Name string `json:"name"`
			}
			if err := json.Unmarshal(args, &a); err != nil {
				return toolError("invalid arguments")
			}
			tok, u, err := s.store.AddUser(a.Name)
			if err != nil {
				return toolError(err.Error())
			}
			return toolJSON(map[string]any{"id": u.ID, "name": u.Name, "token": tok})
		},
	},
	{
		Name:        "user_list",
		Description: "Admin: every user with id, name, created and revoked times (never a token).",
		InputSchema: object(map[string]any{}),
		adminOnly:   true,
		run: func(s *Server, _ *http.Request, _ Identity, _ json.RawMessage) map[string]any {
			return toolJSON(map[string]any{"users": s.store.Users()})
		},
	},
	{
		Name:        "user_revoke",
		Description: "Admin: end a user's token at once.",
		InputSchema: object(map[string]any{"id": strProp("user id from user_list")}, "id"),
		adminOnly:   true,
		run: func(s *Server, _ *http.Request, _ Identity, args json.RawMessage) map[string]any {
			var a struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(args, &a); err != nil {
				return toolError("invalid arguments")
			}
			if err := s.store.Revoke(a.ID); err != nil {
				return toolError(err.Error())
			}
			return toolJSON(map[string]any{"revoked": a.ID})
		},
	},
}

func toolsFor(role Role) []tool {
	out := make([]tool, 0, len(tools))
	for _, t := range tools {
		if !t.adminOnly || role == RoleAdmin {
			out = append(out, t)
		}
	}
	return out
}

func findTool(role Role, name string) (tool, bool) {
	for _, t := range toolsFor(role) {
		if t.Name == name {
			return t, true
		}
	}
	return tool{}, false
}

func toolJSON(v any) map[string]any {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return toolError(err.Error())
	}
	return map[string]any{"content": []map[string]any{{"type": "text", "text": string(b)}}}
}

func toolError(msg string) map[string]any {
	return map[string]any{"content": []map[string]any{{"type": "text", "text": msg}}, "isError": true}
}
