package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"task041-cmsketch/internal/cmsketch"
)

func newTestAPI(t *testing.T) (*httptest.Server, *http.Client) {
	t.Helper()
	svc := cmsketch.NewService()
	srv := httptest.NewServer(New(svc).Handler())
	return srv, srv.Client()
}

func do(t *testing.T, c *http.Client, method, url string, body any) (int, map[string]any) {
	t.Helper()
	var r *bytes.Reader
	if body != nil {
		buf, _ := json.Marshal(body)
		r = bytes.NewReader(buf)
	} else {
		r = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, url, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func createSketch(t *testing.T, c *http.Client, base string, body any) string {
	t.Helper()
	code, out := do(t, c, http.MethodPost, base+"/sketches", body)
	if code != http.StatusOK {
		t.Fatalf("create %v: code=%d body=%v", body, code, out)
	}
	return out["id"].(string)
}

func TestHealthz(t *testing.T) {
	srv, c := newTestAPI(t)
	defer srv.Close()
	resp, err := c.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d want 200", resp.StatusCode)
	}
}

func TestRecommend(t *testing.T) {
	srv, c := newTestAPI(t)
	defer srv.Close()
	code, out := do(t, c, http.MethodPost, srv.URL+"/sketches/recommend", map[string]any{"epsilon": 0.01, "delta": 0.05})
	if code != http.StatusOK {
		t.Fatalf("code=%d body=%v", code, out)
	}
	if out["depth"].(float64) != 3 || out["width"].(float64) != 272 {
		t.Errorf("depth=%v width=%v want 3/272", out["depth"], out["width"])
	}
}

func TestRecommend_Invalid(t *testing.T) {
	srv, c := newTestAPI(t)
	defer srv.Close()
	if code, _ := do(t, c, http.MethodPost, srv.URL+"/sketches/recommend", map[string]any{"epsilon": 0, "delta": 0.05}); code != http.StatusBadRequest {
		t.Errorf("epsilon=0: code=%d want 400", code)
	}
	if code, _ := do(t, c, http.MethodPost, srv.URL+"/sketches/recommend", map[string]any{"epsilon": 0.01}); code != http.StatusBadRequest {
		t.Errorf("missing delta: code=%d want 400", code)
	}
}

func TestCreate_Explicit(t *testing.T) {
	srv, c := newTestAPI(t)
	defer srv.Close()
	id := createSketch(t, c, srv.URL, map[string]any{"depth": 4, "width": 1024, "seed": 7})
	if id == "" {
		t.Fatal("empty id")
	}
}

func TestCreate_InvalidParams(t *testing.T) {
	srv, c := newTestAPI(t)
	defer srv.Close()
	for _, body := range []map[string]any{
		{"depth": 0, "width": 8},
		{"depth": 4, "width": 0},
		{"depth": 4},
	} {
		if code, _ := do(t, c, http.MethodPost, srv.URL+"/sketches", body); code != http.StatusBadRequest {
			t.Errorf("create %v: code=%d want 400", body, code)
		}
	}
}

func TestCreate_FromBudget(t *testing.T) {
	srv, c := newTestAPI(t)
	defer srv.Close()
	code, out := do(t, c, http.MethodPost, srv.URL+"/sketches", map[string]any{"epsilon": 0.1, "delta": 0.1})
	if code != http.StatusOK {
		t.Fatalf("code=%d body=%v", code, out)
	}
	if out["depth"].(float64) != 3 || out["width"].(float64) != 28 {
		t.Errorf("depth=%v width=%v want 3/28", out["depth"], out["width"])
	}
}

func TestAdd_Estimate(t *testing.T) {
	srv, c := newTestAPI(t)
	defer srv.Close()
	id := createSketch(t, c, srv.URL, map[string]any{"depth": 3, "width": 1, "seed": 0})
	code, out := do(t, c, http.MethodPost, srv.URL+"/sketches/"+id+"/add", map[string]any{"item": "A", "count": 5})
	if code != http.StatusOK || out["estimate"].(float64) != 5 {
		t.Fatalf("add: code=%d estimate=%v want 5", code, out["estimate"])
	}
	code, out = do(t, c, http.MethodGet, srv.URL+"/sketches/"+id+"/estimate?item=A", nil)
	if code != http.StatusOK || out["estimate"].(float64) != 5 {
		t.Errorf("estimate: code=%d estimate=%v want 5", code, out["estimate"])
	}
}

func TestAdd_InvalidCount(t *testing.T) {
	srv, c := newTestAPI(t)
	defer srv.Close()
	id := createSketch(t, c, srv.URL, map[string]any{"depth": 2, "width": 8, "seed": 0})
	if code, _ := do(t, c, http.MethodPost, srv.URL+"/sketches/"+id+"/add", map[string]any{"item": "A", "count": 0}); code != http.StatusBadRequest {
		t.Errorf("count=0: code=%d want 400", code)
	}
	// Negative count fails JSON decoding into uint64.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/sketches/"+id+"/add", bytes.NewReader([]byte(`{"item":"A","count":-1}`)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("count=-1: status=%d want 400", resp.StatusCode)
	}
}

func TestHeavyHitters(t *testing.T) {
	srv, c := newTestAPI(t)
	defer srv.Close()
	id := createSketch(t, c, srv.URL, map[string]any{"depth": 2, "width": 1, "seed": 0})
	do(t, c, http.MethodPost, srv.URL+"/sketches/"+id+"/add", map[string]any{"item": "A", "count": 5})
	code, out := do(t, c, http.MethodPost, srv.URL+"/sketches/"+id+"/heavyhitters", map[string]any{"threshold": 4})
	if code != http.StatusOK {
		t.Fatalf("hh: code=%d body=%v", code, out)
	}
	items, _ := out["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["item"] != "A" {
		t.Errorf("hh(4)=%+v want [A]", items)
	}
}

func TestMerge_Mismatch(t *testing.T) {
	srv, c := newTestAPI(t)
	defer srv.Close()
	a := createSketch(t, c, srv.URL, map[string]any{"depth": 2, "width": 1, "seed": 0})
	b := createSketch(t, c, srv.URL, map[string]any{"depth": 2, "width": 1, "seed": 1})
	if code, _ := do(t, c, http.MethodPost, srv.URL+"/sketches/"+a+"/merge", map[string]any{"other_id": b}); code != http.StatusBadRequest {
		t.Errorf("merge mismatch: code=%d want 400", code)
	}
}

func TestNotFound(t *testing.T) {
	srv, c := newTestAPI(t)
	defer srv.Close()
	if code, _ := do(t, c, http.MethodGet, srv.URL+"/sketches/sk-9999", nil); code != http.StatusNotFound {
		t.Errorf("get not found: code=%d want 404", code)
	}
	if code, _ := do(t, c, http.MethodPost, srv.URL+"/sketches/sk-9999/add", map[string]any{"item": "A", "count": 1}); code != http.StatusNotFound {
		t.Errorf("add not found: code=%d want 404", code)
	}
}

func TestDelete(t *testing.T) {
	srv, c := newTestAPI(t)
	defer srv.Close()
	id := createSketch(t, c, srv.URL, map[string]any{"depth": 2, "width": 1, "seed": 0})
	req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/sketches/"+id, nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("delete: status=%d want 204", resp.StatusCode)
	}
	// Second delete is 404.
	req, _ = http.NewRequest(http.MethodDelete, srv.URL+"/sketches/"+id, nil)
	resp, err = c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("delete again: status=%d want 404", resp.StatusCode)
	}
}
