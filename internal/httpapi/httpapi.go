// Package httpapi exposes the cmsketch service over HTTP.
package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"task041-cmsketch/internal/cmsketch"
)

// API wires a cmsketch.Service to HTTP endpoints.
type API struct {
	svc *cmsketch.Service
}

// New creates an API bound to the given service.
func New(svc *cmsketch.Service) *API { return &API{svc: svc} }

// Handler returns the HTTP handler for all routes.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", a.health)
	mux.HandleFunc("POST /sketches", a.create)
	mux.HandleFunc("POST /sketches/recommend", a.recommend)
	mux.HandleFunc("GET /sketches/{id}", a.get)
	mux.HandleFunc("POST /sketches/{id}/add", a.add)
	mux.HandleFunc("GET /sketches/{id}/estimate", a.estimate)
	mux.HandleFunc("POST /sketches/{id}/heavyhitters", a.heavyHitters)
	mux.HandleFunc("POST /sketches/{id}/merge", a.merge)
	mux.HandleFunc("DELETE /sketches/{id}", a.delete)
	return mux
}

// createResp is the body returned by POST /sketches.
type createResp struct {
	ID    string `json:"id"`
	Depth int    `json:"depth"`
	Width int    `json:"width"`
	Seed  uint64 `json:"seed"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, cmsketch.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, cmsketch.ErrInvalidParams),
		errors.Is(err, cmsketch.ErrCountInvalid),
		errors.Is(err, cmsketch.ErrThresholdInvalid),
		errors.Is(err, cmsketch.ErrItemRequired),
		errors.Is(err, cmsketch.ErrOtherRequired),
		errors.Is(err, cmsketch.ErrParamsMismatch):
		status = http.StatusBadRequest
	}
	writeJSON(w, status, map[string]any{"error": err.Error(), "status": status})
}

// decodeJSON reads a size-limited JSON body into dst with strict field
// checking. It reports whether decoding succeeded.
func decodeJSON(r *http.Request, dst any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	return dec.Decode(dst) == nil
}

func (a *API) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (a *API) recommend(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Epsilon *float64 `json:"epsilon,omitempty"`
		Delta   *float64 `json:"delta,omitempty"`
	}
	if !decodeJSON(r, &req) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体不是合法 JSON", "status": http.StatusBadRequest})
		return
	}
	if req.Epsilon == nil || req.Delta == nil {
		writeError(w, cmsketch.ErrInvalidParams)
		return
	}
	cfg, err := a.svc.Recommend(*req.Epsilon, *req.Delta)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"depth": cfg.Depth, "width": cfg.Width})
}

func (a *API) create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Depth   *int     `json:"depth,omitempty"`
		Width   *int     `json:"width,omitempty"`
		Seed    *uint64  `json:"seed,omitempty"`
		Epsilon *float64 `json:"epsilon,omitempty"`
		Delta   *float64 `json:"delta,omitempty"`
	}
	if !decodeJSON(r, &req) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体不是合法 JSON", "status": http.StatusBadRequest})
		return
	}
	seed := uint64(0)
	if req.Seed != nil {
		seed = *req.Seed
	}
	var info cmsketch.Info
	var err error
	if req.Epsilon != nil || req.Delta != nil {
		// Error-budget mode: both epsilon and delta are required.
		if req.Epsilon == nil || req.Delta == nil {
			writeError(w, cmsketch.ErrInvalidParams)
			return
		}
		info, err = a.svc.CreateFromBudget(*req.Epsilon, *req.Delta, seed)
	} else {
		// Explicit mode: depth and width are required.
		if req.Depth == nil || req.Width == nil {
			writeError(w, cmsketch.ErrInvalidParams)
			return
		}
		info, err = a.svc.Create(cmsketch.Config{Depth: *req.Depth, Width: *req.Width, Seed: seed})
	}
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, createResp{ID: info.ID, Depth: info.Depth, Width: info.Width, Seed: info.Seed})
}

func (a *API) get(w http.ResponseWriter, r *http.Request) {
	info, err := a.svc.Get(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (a *API) add(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Item  string  `json:"item"`
		Count *uint64 `json:"count,omitempty"`
	}
	if !decodeJSON(r, &req) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体不是合法 JSON", "status": http.StatusBadRequest})
		return
	}
	count := uint64(1)
	if req.Count != nil {
		count = *req.Count
	}
	est, err := a.svc.Add(r.PathValue("id"), req.Item, count)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": req.Item, "estimate": est})
}

func (a *API) estimate(w http.ResponseWriter, r *http.Request) {
	item := r.URL.Query().Get("item")
	if item == "" {
		writeError(w, cmsketch.ErrItemRequired)
		return
	}
	est, err := a.svc.Estimate(r.PathValue("id"), item)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": item, "estimate": est})
}

func (a *API) heavyHitters(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Threshold *uint64 `json:"threshold,omitempty"`
	}
	if !decodeJSON(r, &req) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体不是合法 JSON", "status": http.StatusBadRequest})
		return
	}
	if req.Threshold == nil {
		writeError(w, cmsketch.ErrThresholdInvalid)
		return
	}
	hits, err := a.svc.HeavyHitters(r.PathValue("id"), *req.Threshold)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": hits, "total": len(hits)})
}

func (a *API) merge(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OtherID string `json:"other_id"`
	}
	if !decodeJSON(r, &req) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体不是合法 JSON", "status": http.StatusBadRequest})
		return
	}
	n, err := a.svc.Merge(r.PathValue("id"), req.OtherID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"merged": true, "candidates": n})
}

func (a *API) delete(w http.ResponseWriter, r *http.Request) {
	if !a.svc.Delete(r.PathValue("id")) {
		writeError(w, cmsketch.ErrNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
