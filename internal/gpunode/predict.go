package gpunode

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"
)

const (
	maxImageBytes  = 20 << 20
	maxResultBytes = 32 << 20
)

var (
	errNoDeploy   = errors.New("no such deploy")
	errImageQuota = errors.New("image quota used up")
)

// servePredict forwards one image to a deploy's unix socket. Only the deploy's
// owner (or the admin) may call it; only the body and a checked threshold are
// passed on, and each answered image is charged to the owner.
func (s *Server) servePredict(w http.ResponseWriter, r *http.Request) {
	id, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if s.mgr == nil {
		http.NotFound(w, r)
		return
	}
	deployID := r.PathValue("id")
	sock, err := s.mgr.DeploySocket(id, deployID)
	switch {
	case errors.Is(err, errNoDeploy):
		http.Error(w, "no such deploy", http.StatusNotFound)
		return
	case errors.Is(err, errImageQuota):
		http.Error(w, err.Error(), http.StatusTooManyRequests)
		return
	case err != nil:
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	th := 0.5
	if q := r.URL.Query().Get("threshold"); q != "" {
		v, err := strconv.ParseFloat(q, 64)
		if err != nil || v <= 0 || v >= 1 {
			http.Error(w, "threshold must be between 0 and 1", http.StatusBadRequest)
			return
		}
		th = v
	}
	img, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxImageBytes))
	if err != nil || len(img) == 0 {
		http.Error(w, "send one image of at most 20 MB as the body", http.StatusRequestEntityTooLarge)
		return
	}
	req, _ := http.NewRequestWithContext(r.Context(), http.MethodPost,
		"http://deploy/predict?threshold="+strconv.FormatFloat(th, 'f', 3, 64), bytes.NewReader(img))
	req.Header.Set("Content-Type", "application/octet-stream")
	c := unixClient(sock)
	c.Timeout = 60 * time.Second
	resp, err := c.Do(req)
	if err != nil {
		http.Error(w, "deploy did not answer", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, maxResultBytes))
	if err != nil {
		http.Error(w, "deploy answer cut short", http.StatusBadGateway)
		return
	}
	if resp.StatusCode == http.StatusOK {
		s.mgr.CountImage(deployID)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(out)
}
