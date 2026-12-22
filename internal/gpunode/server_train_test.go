package gpunode

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// tool calls a tool and decodes its JSON text; it fails the test on a tool error unless wantErr.
func (r *rig) tool(token, name string, args any, wantErr bool) map[string]any {
	r.t.Helper()
	b, _ := json.Marshal(args)
	_, body := r.rpc(token, call(name, string(b)))
	if body["error"] != nil {
		if wantErr {
			return nil
		}
		r.t.Fatalf("%s: JSON-RPC error %v", name, body["error"])
	}
	text, isErr := toolText(r.t, body)
	if isErr != wantErr {
		r.t.Fatalf("%s(%s): isError=%v: %s", name, b, isErr, text)
	}
	if isErr {
		return map[string]any{"error": text}
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		r.t.Fatalf("%s: %s", name, text)
	}
	return out
}

func (r *rig) predict(token, deployID string, body string) (int, string) {
	r.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, r.srv.URL+"/d/"+deployID+"/predict?threshold=0.3", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestTrainAndDeployOverMCP(t *testing.T) {
	r := newRig(t)
	list := `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	_, ub := r.rpc(r.user, list)
	_, ab := r.rpc(r.admin, list)
	user, admin := toolNames(t, ub), toolNames(t, ab)
	for _, n := range []string{"recipe_list", "dataset_upload", "dataset_list", "dataset_delete", "train_submit", "train_status",
		"train_logs", "train_cancel", "model_list", "deploy_create", "deploy_list", "deploy_logs", "deploy_stop"} {
		if !user[n] || !admin[n] {
			t.Errorf("%s missing for user or admin", n)
		}
	}
	for _, n := range []string{"quota_set", "user_pause"} {
		if user[n] || !admin[n] {
			t.Errorf("%s: user %v admin %v", n, user[n], admin[n])
		}
	}

	// no quota yet: nothing may train
	zip, _ := os.ReadFile(writeZip(t, goodCOCO()))
	r.tool(r.user, "dataset_upload", map[string]any{"name": "stacks", "offset": 0, "data_base64": base64.StdEncoding.EncodeToString(zip[:100])}, false)
	up := r.tool(r.user, "dataset_upload", map[string]any{"name": "stacks", "offset": 100, "data_base64": base64.StdEncoding.EncodeToString(zip[100:]), "done": true}, false)
	if ds := up["dataset"].(map[string]any); ds["images"].(float64) != 4 {
		t.Fatalf("upload %v", up)
	}
	sub := map[string]any{"recipe": "rfdetr-seg", "dataset": "stacks", "model": "flare-seg", "params": map[string]any{"epochs": 1, "select_classes": []string{"smoke"}}}
	r.tool(r.user, "train_submit", sub, true)
	if out := r.tool(r.user, "quota_set", map[string]any{"user": "lew", "gpu_minutes": 60}, true); out != nil {
		t.Fatal("a user set a quota")
	}
	r.tool(r.admin, "quota_set", map[string]any{"user": "lew", "gpu_minutes": 120, "vram_mib": 6000, "images": 2}, false)

	// unknown fields and shell-looking values are refused, not passed on
	r.tool(r.user, "train_submit", map[string]any{"recipe": "rfdetr-seg", "dataset": "stacks", "model": "m", "command": "rm -rf /"}, true)
	r.tool(r.user, "train_submit", map[string]any{"recipe": "rfdetr-seg", "dataset": "stacks", "model": "m", "params": map[string]any{"size": "nano; id"}}, true)
	r.tool(r.user, "train_submit", map[string]any{"recipe": "rfdetr-seg", "dataset": "stacks", "model": "m", "params": map[string]any{"select_classes": []string{"nope"}}}, true)

	job := r.tool(r.user, "train_submit", sub, false)
	id := job["id"].(string)
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := r.tool(r.user, "train_status", map[string]any{"id": id}, false)
		if st["state"] == "succeeded" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %v", st)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if logs := r.tool(r.user, "train_logs", map[string]any{"id": id}, false); !strings.Contains(logs["log"].(string), "epoch 1 done") {
		t.Errorf("logs %v", logs)
	}
	models := r.tool(r.user, "model_list", map[string]any{}, false)["models"].([]any)
	if len(models) != 1 || models[0].(map[string]any)["version"].(float64) != 1 {
		t.Fatalf("models %v", models)
	}
	if strings.Contains(fmt.Sprint(models), r.userID+"/") {
		t.Errorf("model_list leaks server paths: %v", models)
	}

	dep := r.tool(r.user, "deploy_create", map[string]any{"model": "flare-seg", "ttl_minutes": 30}, false)
	did := dep["id"].(string)
	if dep["predict_path"] != "/d/"+did+"/predict" {
		t.Errorf("deploy %v", dep)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		st := r.tool(r.user, "deploy_list", map[string]any{}, false)["deploys"].([]any)[0].(map[string]any)
		if st["ready"] == true {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("deploy %v", st)
		}
		time.Sleep(10 * time.Millisecond)
	}

	if code, _ := r.predict("", did, "img"); code != http.StatusUnauthorized {
		t.Errorf("no token: %d", code)
	}
	other := r.tool(r.admin, "user_create", map[string]any{"name": "mallory"}, false)["token"].(string)
	if code, _ := r.predict(other, did, "img"); code != http.StatusNotFound {
		t.Errorf("another user's token: %d, want 404", code)
	}
	code, body := r.predict(r.user, did, "jpegbytes")
	if code != http.StatusOK || !strings.Contains(body, `"bytes":9`) {
		t.Fatalf("predict %d %s", code, body)
	}
	r.predict(r.user, did, "x")
	if code, _ := r.predict(r.user, did, "x"); code != http.StatusTooManyRequests {
		t.Errorf("third image over a quota of 2: %d, want 429", code)
	}
	usage := r.tool(r.user, "my_usage", map[string]any{}, false)
	if u := usage["usage"].(map[string]any); u["imagesUsed"].(float64) != 2 {
		t.Errorf("usage %v", usage)
	}

	// the admin stops the deploy and pauses the user
	r.tool(r.admin, "deploy_stop", map[string]any{"id": did}, false)
	r.tool(r.admin, "user_pause", map[string]any{"user": r.userID, "paused": true}, false)
	r.tool(r.user, "train_submit", sub, true)
}
