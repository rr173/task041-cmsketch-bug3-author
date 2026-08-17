// Package selfcheck runs an end-to-end verification of the cmsketch service
// against an in-process HTTP server. It is invoked by the --smoke-test flag
// and exits the process on completion.
//
// Each scenario builds its own fresh service+server so global state never
// leaks between scenarios.
package selfcheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"

	"task041-cmsketch/internal/cmsketch"
	"task041-cmsketch/internal/httpapi"
)

// client wraps a fresh httptest server bound to a fresh service.
type client struct {
	base string
	c    *http.Client
	srv  *httptest.Server
}

func newClient() *client {
	svc := cmsketch.NewService()
	srv := httptest.NewServer(httpapi.New(svc).Handler())
	return &client{base: srv.URL, c: srv.Client(), srv: srv}
}

func (cl *client) close() { cl.srv.Close() }

func (cl *client) post(path string, body any) (int, map[string]any) {
	buf, _ := json.Marshal(body)
	return cl.postJSONRaw(path, buf)
}

// postJSONRaw posts a raw JSON body (used to send values that json.Marshal
// would refuse, such as a negative number where a uint64 is expected).
func (cl *client) postJSONRaw(path string, raw []byte) (int, map[string]any) {
	req, _ := http.NewRequest(http.MethodPost, cl.base+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	resp, err := cl.c.Do(req)
	if err != nil {
		return 0, nil
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	if len(data) > 0 {
		_ = json.Unmarshal(data, &out)
	}
	return resp.StatusCode, out
}

func (cl *client) get(path string) (int, map[string]any) {
	resp, err := cl.c.Get(cl.base + path)
	if err != nil {
		return 0, nil
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	if len(data) > 0 {
		_ = json.Unmarshal(data, &out)
	}
	return resp.StatusCode, out
}

func (cl *client) del(path string) int {
	req, _ := http.NewRequest(http.MethodDelete, cl.base+path, nil)
	resp, err := cl.c.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

// eqFloat compares a JSON-decoded number to an expected float.
func eqFloat(v any, want float64) bool {
	f, ok := v.(float64)
	return ok && f == want
}

// Run exercises the full HTTP API across isolated scenarios, returning nil if
// every behavior matches the specification.
func Run() error {
	scenarios := []struct {
		name string
		fn   func() error
	}{
		{"健康检查", scenarioHealth},
		{"recommend 公式与取值域", scenarioRecommend},
		{"recommend 非法参数 400", scenarioRecommendInvalid},
		{"创建草图显式参数", scenarioCreateExplicit},
		{"创建草图由误差率反推", scenarioCreateFromBudget},
		{"创建草图非法参数 400", scenarioCreateInvalid},
		{"add 与 estimate 精确计数", scenarioAddEstimateExact},
		{"从未添加事件 estimate 返回 0", scenarioNeverAddedZero},
		{"只高估不低估", scenarioOverestimate},
		{"estimate 单调性", scenarioMonotonic},
		{"add 非法 count 400", scenarioAddInvalidCount},
		{"heavy hitters 单事件阈值过滤", scenarioHeavyHittersSingle},
		{"heavy hitters 两事件排序", scenarioHeavyHittersTwo},
		{"heavy hitters 非法 threshold 400", scenarioHeavyHittersInvalidThreshold},
		{"查询草图元信息", scenarioGetInfo},
		{"merge 合并计数与候选集", scenarioMerge},
		{"merge 参数不匹配 400", scenarioMergeMismatch},
		{"merge 被合并草图不存在 404", scenarioMergeOtherNotFound},
		{"不存在草图返回 404", scenarioNotFound},
		{"删除草图", scenarioDelete},
	}
	for _, sc := range scenarios {
		if err := sc.fn(); err != nil {
			return fmt.Errorf("%s: %w", sc.name, err)
		}
	}
	return nil
}

func scenarioHealth() error {
	cl := newClient()
	defer cl.close()
	code, body := cl.get("/healthz")
	if code != http.StatusOK || body["status"] != "ok" {
		return fmt.Errorf("healthz: code=%d body=%v", code, body)
	}
	return nil
}

func scenarioRecommend() error {
	cl := newClient()
	defer cl.close()
	for _, tc := range []struct {
		eps, delta float64
		depth, width int
	}{
		{0.01, 0.05, 3, 272},
		{0.1, 0.1, 3, 28},
		{1.0, 1.0, 1, 3},
	} {
		code, body := cl.post("/sketches/recommend", map[string]any{"epsilon": tc.eps, "delta": tc.delta})
		if code != http.StatusOK {
			return fmt.Errorf("recommend(%v,%v): code=%d body=%v", tc.eps, tc.delta, code, body)
		}
		if !eqFloat(body["depth"], float64(tc.depth)) || !eqFloat(body["width"], float64(tc.width)) {
			return fmt.Errorf("recommend(%v,%v): depth=%v width=%v want %d/%d", tc.eps, tc.delta, body["depth"], body["width"], tc.depth, tc.width)
		}
	}
	return nil
}

func scenarioRecommendInvalid() error {
	cl := newClient()
	defer cl.close()
	for _, tc := range []struct {
		eps, delta float64
	}{
		{0, 0.05},    // epsilon must be > 0
		{1.5, 0.05},  // epsilon must be <= 1
		{0.01, 0},    // delta must be > 0
		{0.01, 1.5},  // delta must be <= 1
	} {
		code, body := cl.post("/sketches/recommend", map[string]any{"epsilon": tc.eps, "delta": tc.delta})
		if code != http.StatusBadRequest {
			return fmt.Errorf("recommend(%v,%v): code=%d want 400 body=%v", tc.eps, tc.delta, code, body)
		}
	}
	// Missing one of epsilon/delta is also rejected.
	if code, _ := cl.post("/sketches/recommend", map[string]any{"epsilon": 0.01}); code != http.StatusBadRequest {
		return fmt.Errorf("recommend missing delta: code=%d want 400", code)
	}
	return nil
}

func scenarioCreateExplicit() error {
	cl := newClient()
	defer cl.close()
	code, body := cl.post("/sketches", map[string]any{"depth": 3, "width": 1, "seed": 7})
	if code != http.StatusOK {
		return fmt.Errorf("create: code=%d body=%v", code, body)
	}
	if body["id"] == nil || body["id"] == "" {
		return fmt.Errorf("create: missing id: %v", body)
	}
	if !eqFloat(body["depth"], 3) || !eqFloat(body["width"], 1) || !eqFloat(body["seed"], 7) {
		return fmt.Errorf("create: depth=%v width=%v seed=%v want 3/1/7", body["depth"], body["width"], body["seed"])
	}
	// Default seed when omitted.
	code, body = cl.post("/sketches", map[string]any{"depth": 2, "width": 8})
	if code != http.StatusOK || !eqFloat(body["seed"], 0) {
		return fmt.Errorf("create default seed: code=%d body=%v", code, body)
	}
	return nil
}

func scenarioCreateFromBudget() error {
	cl := newClient()
	defer cl.close()
	code, body := cl.post("/sketches", map[string]any{"epsilon": 0.01, "delta": 0.05})
	if code != http.StatusOK {
		return fmt.Errorf("create budget: code=%d body=%v", code, body)
	}
	if !eqFloat(body["depth"], 3) || !eqFloat(body["width"], 272) || !eqFloat(body["seed"], 0) {
		return fmt.Errorf("create budget: depth=%v width=%v seed=%v want 3/272/0", body["depth"], body["width"], body["seed"])
	}
	return nil
}

func scenarioCreateInvalid() error {
	cl := newClient()
	defer cl.close()
	for _, body := range []map[string]any{
		{"depth": 0, "width": 8},
		{"depth": 4, "width": 0},
		{"depth": 4}, // missing width
		{"width": 8}, // missing depth
	} {
		code, resp := cl.post("/sketches", body)
		if code != http.StatusBadRequest {
			return fmt.Errorf("create %v: code=%d want 400 body=%v", body, code, resp)
		}
	}
	return nil
}

func scenarioAddEstimateExact() error {
	cl := newClient()
	defer cl.close()
	_, body := cl.post("/sketches", map[string]any{"depth": 3, "width": 1, "seed": 0})
	id := body["id"].(string)
	// add A five times; with width=1 and a single item there is no collision,
	// so the estimate is exact.
	code, body := cl.post("/sketches/"+id+"/add", map[string]any{"item": "A", "count": 5})
	if code != http.StatusOK || !eqFloat(body["estimate"], 5) {
		return fmt.Errorf("add A: code=%d estimate=%v want 5", code, body["estimate"])
	}
	// count defaults to 1.
	code, body = cl.post("/sketches/"+id+"/add", map[string]any{"item": "A"})
	if code != http.StatusOK || !eqFloat(body["estimate"], 6) {
		return fmt.Errorf("add A default: code=%d estimate=%v want 6", code, body["estimate"])
	}
	code, body = cl.get("/sketches/" + id + "/estimate?item=A")
	if code != http.StatusOK || !eqFloat(body["estimate"], 6) {
		return fmt.Errorf("estimate A: code=%d estimate=%v want 6", code, body["estimate"])
	}
	return nil
}

func scenarioNeverAddedZero() error {
	cl := newClient()
	defer cl.close()
	_, body := cl.post("/sketches", map[string]any{"depth": 2, "width": 8, "seed": 0})
	id := body["id"].(string)
	// An empty sketch has all-zero counters, so any item estimates to 0.
	code, body := cl.get("/sketches/" + id + "/estimate?item=ghost")
	if code != http.StatusOK || !eqFloat(body["estimate"], 0) {
		return fmt.Errorf("never-added: code=%d estimate=%v want 0", code, body["estimate"])
	}
	return nil
}

func scenarioOverestimate() error {
	cl := newClient()
	defer cl.close()
	_, body := cl.post("/sketches", map[string]any{"depth": 2, "width": 1, "seed": 0})
	id := body["id"].(string)
	cl.post("/sketches/"+id+"/add", map[string]any{"item": "A", "count": 3})
	cl.post("/sketches/"+id+"/add", map[string]any{"item": "B", "count": 2})
	// width=1 forces A and B into the same single column; estimate(A) = 5,
	// which is greater than A's true count of 3.
	code, body := cl.get("/sketches/" + id + "/estimate?item=A")
	if code != http.StatusOK || !eqFloat(body["estimate"], 5) {
		return fmt.Errorf("overestimate: code=%d estimate=%v want 5 (> true 3)", code, body["estimate"])
	}
	return nil
}

func scenarioMonotonic() error {
	cl := newClient()
	defer cl.close()
	_, body := cl.post("/sketches", map[string]any{"depth": 2, "width": 1, "seed": 0})
	id := body["id"].(string)
	_, b1 := cl.post("/sketches/"+id+"/add", map[string]any{"item": "A", "count": 1})
	_, b2 := cl.post("/sketches/"+id+"/add", map[string]any{"item": "A", "count": 1})
	e1, _ := b1["estimate"].(float64)
	e2, _ := b2["estimate"].(float64)
	if e1 != 1 || e2 != 2 {
		return fmt.Errorf("monotonic: e1=%v e2=%v want 1/2", e1, e2)
	}
	if e2 < e1 {
		return fmt.Errorf("monotonic: estimate decreased %v -> %v", e1, e2)
	}
	return nil
}

func scenarioAddInvalidCount() error {
	cl := newClient()
	defer cl.close()
	_, body := cl.post("/sketches", map[string]any{"depth": 2, "width": 8, "seed": 0})
	id := body["id"].(string)
	// count=0 is rejected (must be a positive integer).
	if code, _ := cl.post("/sketches/"+id+"/add", map[string]any{"item": "A", "count": 0}); code != http.StatusBadRequest {
		return fmt.Errorf("add count=0: code=%d want 400", code)
	}
	// count=-1 is not a valid uint64 and fails JSON decoding -> 400.
	if code, _ := cl.postJSONRaw("/sketches/"+id+"/add", []byte(`{"item":"A","count":-1}`)); code != http.StatusBadRequest {
		return fmt.Errorf("add count=-1: code=%d want 400", code)
	}
	// Empty item is rejected.
	if code, _ := cl.post("/sketches/"+id+"/add", map[string]any{"item": "", "count": 1}); code != http.StatusBadRequest {
		return fmt.Errorf("add empty item: code=%d want 400", code)
	}
	return nil
}

func scenarioHeavyHittersSingle() error {
	cl := newClient()
	defer cl.close()
	_, body := cl.post("/sketches", map[string]any{"depth": 2, "width": 1, "seed": 0})
	id := body["id"].(string)
	cl.post("/sketches/"+id+"/add", map[string]any{"item": "A", "count": 5})
	// Single item, no other item to inflate it: estimate is exactly 5.
	code, body := cl.post("/sketches/"+id+"/heavyhitters", map[string]any{"threshold": 4})
	if code != http.StatusOK {
		return fmt.Errorf("hh(4): code=%d body=%v", code, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		return fmt.Errorf("hh(4): len=%d want 1 body=%v", len(items), body)
	}
	first, _ := items[0].(map[string]any)
	if first["item"] != "A" || !eqFloat(first["estimate"], 5) {
		return fmt.Errorf("hh(4): item=%v estimate=%v want A/5", first["item"], first["estimate"])
	}
	// threshold above the estimate returns nothing.
	code, body = cl.post("/sketches/"+id+"/heavyhitters", map[string]any{"threshold": 6})
	if code != http.StatusOK || !eqFloat(body["total"], 0) {
		return fmt.Errorf("hh(6): code=%d total=%v want 0", code, body["total"])
	}
	return nil
}

func scenarioHeavyHittersTwo() error {
	cl := newClient()
	defer cl.close()
	// A wide sketch: with depth=4 and width=65536 the probability that two
	// distinct items collide in all four rows is (1/65536)^4 ~= 5e-20, so
	// estimate(A)=5 and estimate(B)=3 hold deterministically in practice.
	_, body := cl.post("/sketches", map[string]any{"depth": 4, "width": 65536, "seed": 0})
	id := body["id"].(string)
	cl.post("/sketches/"+id+"/add", map[string]any{"item": "A", "count": 5})
	cl.post("/sketches/"+id+"/add", map[string]any{"item": "B", "count": 3})

	// estimate(A)=5, estimate(B)=3 (no full collision).
	_, bA := cl.get("/sketches/" + id + "/estimate?item=A")
	_, bB := cl.get("/sketches/" + id + "/estimate?item=B")
	if !eqFloat(bA["estimate"], 5) || !eqFloat(bB["estimate"], 3) {
		return fmt.Errorf("estimates: A=%v B=%v want 5/3", bA["estimate"], bB["estimate"])
	}
	// threshold=4 -> only A; threshold=3 -> A then B (estimate desc).
	code, body := cl.post("/sketches/"+id+"/heavyhitters", map[string]any{"threshold": 4})
	if code != http.StatusOK {
		return fmt.Errorf("hh(4): code=%d", code)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		return fmt.Errorf("hh(4): len=%d want 1", len(items))
	}
	if items[0].(map[string]any)["item"] != "A" {
		return fmt.Errorf("hh(4): first=%v want A", items[0])
	}
	code, body = cl.post("/sketches/"+id+"/heavyhitters", map[string]any{"threshold": 3})
	items, _ = body["items"].([]any)
	if len(items) != 2 {
		return fmt.Errorf("hh(3): len=%d want 2 body=%v", len(items), body)
	}
	if items[0].(map[string]any)["item"] != "A" || items[1].(map[string]any)["item"] != "B" {
		return fmt.Errorf("hh(3): order=%v,%v want A,B", items[0], items[1])
	}
	return nil
}

func scenarioHeavyHittersInvalidThreshold() error {
	cl := newClient()
	defer cl.close()
	_, body := cl.post("/sketches", map[string]any{"depth": 2, "width": 8, "seed": 0})
	id := body["id"].(string)
	// threshold=-1 is not a valid uint64 -> JSON decode error -> 400.
	if code, _ := cl.postJSONRaw("/sketches/"+id+"/heavyhitters", []byte(`{"threshold":-1}`)); code != http.StatusBadRequest {
		return fmt.Errorf("hh threshold=-1: code=%d want 400", code)
	}
	// Missing threshold field -> 400.
	if code, _ := cl.post("/sketches/"+id+"/heavyhitters", map[string]any{}); code != http.StatusBadRequest {
		return fmt.Errorf("hh missing threshold: code=%d want 400", code)
	}
	// threshold=0 is valid: returns all candidates (>= 0).
	cl.post("/sketches/"+id+"/add", map[string]any{"item": "A", "count": 1})
	code, body := cl.post("/sketches/"+id+"/heavyhitters", map[string]any{"threshold": 0})
	if code != http.StatusOK || !eqFloat(body["total"], 1) {
		return fmt.Errorf("hh(0): code=%d total=%v want 1", code, body["total"])
	}
	return nil
}

func scenarioGetInfo() error {
	cl := newClient()
	defer cl.close()
	_, body := cl.post("/sketches", map[string]any{"depth": 3, "width": 1, "seed": 9})
	id := body["id"].(string)
	cl.post("/sketches/"+id+"/add", map[string]any{"item": "A", "count": 1})
	cl.post("/sketches/"+id+"/add", map[string]any{"item": "B", "count": 1})
	code, body := cl.get("/sketches/" + id)
	if code != http.StatusOK {
		return fmt.Errorf("get: code=%d body=%v", code, body)
	}
	if !eqFloat(body["depth"], 3) || !eqFloat(body["width"], 1) || !eqFloat(body["seed"], 9) || !eqFloat(body["candidates"], 2) {
		return fmt.Errorf("get: depth=%v width=%v seed=%v candidates=%v want 3/1/9/2", body["depth"], body["width"], body["seed"], body["candidates"])
	}
	return nil
}

func scenarioMerge() error {
	cl := newClient()
	defer cl.close()
	_, b1 := cl.post("/sketches", map[string]any{"depth": 2, "width": 1, "seed": 0})
	s1 := b1["id"].(string)
	_, b2 := cl.post("/sketches", map[string]any{"depth": 2, "width": 1, "seed": 0})
	s2 := b2["id"].(string)
	cl.post("/sketches/"+s1+"/add", map[string]any{"item": "A", "count": 3})
	cl.post("/sketches/"+s2+"/add", map[string]any{"item": "A", "count": 2})
	// Merge s2 into s1: counters add, candidate set unions.
	code, body := cl.post("/sketches/"+s1+"/merge", map[string]any{"other_id": s2})
	if code != http.StatusOK || body["merged"] != true || !eqFloat(body["candidates"], 1) {
		return fmt.Errorf("merge: code=%d body=%v want merged=true candidates=1", code, body)
	}
	// estimate(A) on s1 is now 5 (3 + 2).
	code, body = cl.get("/sketches/" + s1 + "/estimate?item=A")
	if code != http.StatusOK || !eqFloat(body["estimate"], 5) {
		return fmt.Errorf("merge estimate A: code=%d estimate=%v want 5", code, body["estimate"])
	}
	// s2 is unchanged.
	code, body = cl.get("/sketches/" + s2 + "/estimate?item=A")
	if code != http.StatusOK || !eqFloat(body["estimate"], 2) {
		return fmt.Errorf("merge s2 unchanged: estimate=%v want 2", body["estimate"])
	}
	// Candidate union across distinct items.
	_, b3 := cl.post("/sketches", map[string]any{"depth": 2, "width": 1, "seed": 0})
	s3 := b3["id"].(string)
	cl.post("/sketches/"+s3+"/add", map[string]any{"item": "B", "count": 1})
	code, body = cl.post("/sketches/"+s1+"/merge", map[string]any{"other_id": s3})
	if code != http.StatusOK || !eqFloat(body["candidates"], 2) {
		return fmt.Errorf("merge union: candidates=%v want 2", body["candidates"])
	}
	return nil
}

func scenarioMergeMismatch() error {
	cl := newClient()
	defer cl.close()
	_, b1 := cl.post("/sketches", map[string]any{"depth": 2, "width": 1, "seed": 0})
	s1 := b1["id"].(string)
	_, b2 := cl.post("/sketches", map[string]any{"depth": 2, "width": 1, "seed": 1})
	s2 := b2["id"].(string)
	code, body := cl.post("/sketches/"+s1+"/merge", map[string]any{"other_id": s2})
	if code != http.StatusBadRequest {
		return fmt.Errorf("merge mismatch: code=%d want 400 body=%v", code, body)
	}
	// Width mismatch is also rejected.
	_, b3 := cl.post("/sketches", map[string]any{"depth": 2, "width": 2, "seed": 0})
	s3 := b3["id"].(string)
	code, _ = cl.post("/sketches/"+s1+"/merge", map[string]any{"other_id": s3})
	if code != http.StatusBadRequest {
		return fmt.Errorf("merge width mismatch: code=%d want 400", code)
	}
	return nil
}

func scenarioMergeOtherNotFound() error {
	cl := newClient()
	defer cl.close()
	_, b1 := cl.post("/sketches", map[string]any{"depth": 2, "width": 1, "seed": 0})
	s1 := b1["id"].(string)
	code, _ := cl.post("/sketches/"+s1+"/merge", map[string]any{"other_id": "sk-9999"})
	if code != http.StatusNotFound {
		return fmt.Errorf("merge other not found: code=%d want 404", code)
	}
	// Empty other_id is a 400 (validation before lookup).
	code, _ = cl.post("/sketches/"+s1+"/merge", map[string]any{"other_id": ""})
	if code != http.StatusBadRequest {
		return fmt.Errorf("merge empty other_id: code=%d want 400", code)
	}
	return nil
}

func scenarioNotFound() error {
	cl := newClient()
	defer cl.close()
	if code, _ := cl.get("/sketches/sk-9999"); code != http.StatusNotFound {
		return fmt.Errorf("get not found: code=%d want 404", code)
	}
	if code, _ := cl.post("/sketches/sk-9999/add", map[string]any{"item": "A", "count": 1}); code != http.StatusNotFound {
		return fmt.Errorf("add not found: code=%d want 404", code)
	}
	if code, _ := cl.get("/sketches/sk-9999/estimate?item=A"); code != http.StatusNotFound {
		return fmt.Errorf("estimate not found: code=%d want 404", code)
	}
	if code, _ := cl.post("/sketches/sk-9999/heavyhitters", map[string]any{"threshold": 1}); code != http.StatusNotFound {
		return fmt.Errorf("hh not found: code=%d want 404", code)
	}
	if code := cl.del("/sketches/sk-9999"); code != http.StatusNotFound {
		return fmt.Errorf("delete not found: code=%d want 404", code)
	}
	return nil
}

func scenarioDelete() error {
	cl := newClient()
	defer cl.close()
	_, body := cl.post("/sketches", map[string]any{"depth": 2, "width": 1, "seed": 0})
	id := body["id"].(string)
	if code := cl.del("/sketches/" + id); code != http.StatusNoContent {
		return fmt.Errorf("delete: code=%d want 204", code)
	}
	if code, _ := cl.get("/sketches/" + id); code != http.StatusNotFound {
		return fmt.Errorf("get after delete: code=%d want 404", code)
	}
	return nil
}
