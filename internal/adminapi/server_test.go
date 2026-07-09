package adminapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/drcode-pl/metrics-server-mock/internal/store"
)

func newTestServer(t *testing.T) (*store.Store, *httptest.Server) {
	t.Helper()
	st := store.New()
	ts := httptest.NewServer(New(st).Handler())
	t.Cleanup(ts.Close)
	return st, ts
}

func do(t *testing.T, ts *httptest.Server, method, path, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestPutSinglePod(t *testing.T) {
	st, ts := newTestServer(t)
	resp := do(t, ts, "PUT", "/api/v1/pods/default/web",
		`{"cpu":"100m","memory":"64Mi","nodeName":"node-1"}`)
	if resp.StatusCode != 204 {
		t.Fatalf("code = %d, want 204", resp.StatusCode)
	}
	pm, ok := st.Get("default", "web")
	if !ok {
		t.Fatal("pod not in store")
	}
	if pm.NodeName != "node-1" {
		t.Errorf("nodeName = %q", pm.NodeName)
	}
	// single synthesized container named after the pod
	if len(pm.Containers) != 1 || pm.Containers[0].Name != "web" {
		t.Fatalf("containers = %+v", pm.Containers)
	}
	if pm.Containers[0].CPU.String() != "100m" || pm.Containers[0].Memory.String() != "64Mi" {
		t.Errorf("usage = %s/%s", pm.Containers[0].CPU.String(), pm.Containers[0].Memory.String())
	}
}

func TestPutPodExplicitContainers(t *testing.T) {
	st, ts := newTestServer(t)
	resp := do(t, ts, "PUT", "/api/v1/pods/default/web",
		`{"cpu":"999","containers":[
			{"name":"app","cpu":"80m","memory":"48Mi"},
			{"name":"sidecar","cpu":"20m","memory":"16Mi"}]}`)
	if resp.StatusCode != 204 {
		t.Fatalf("code = %d", resp.StatusCode)
	}
	pm, _ := st.Get("default", "web")
	if len(pm.Containers) != 2 {
		t.Fatalf("containers = %d, want 2 (explicit containers win over top-level cpu)", len(pm.Containers))
	}
	if pm.Containers[0].Name != "app" || pm.Containers[0].CPU.String() != "80m" {
		t.Errorf("containers[0] = %+v", pm.Containers[0])
	}
}

func TestPutPodBadQuantity(t *testing.T) {
	_, ts := newTestServer(t)
	resp := do(t, ts, "PUT", "/api/v1/pods/default/web", `{"cpu":"lots","memory":"64Mi"}`)
	if resp.StatusCode != 400 {
		t.Fatalf("code = %d, want 400", resp.StatusCode)
	}
	var e struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&e); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e.Error, "cpu") || !strings.Contains(e.Error, "lots") {
		t.Errorf("error should name field and value: %q", e.Error)
	}
}

func TestPutPodBadJSON(t *testing.T) {
	_, ts := newTestServer(t)
	resp := do(t, ts, "PUT", "/api/v1/pods/default/web", `{not json`)
	if resp.StatusCode != 400 {
		t.Fatalf("code = %d, want 400", resp.StatusCode)
	}
}

func TestBulkReplace(t *testing.T) {
	st, ts := newTestServer(t)
	do(t, ts, "PUT", "/api/v1/pods/default/old", `{"cpu":"1m","memory":"1Mi"}`)

	resp := do(t, ts, "PUT", "/api/v1/pods", `[
		{"namespace":"default","name":"a","cpu":"100m","memory":"32Mi","nodeName":"node-1"},
		{"namespace":"kube-system","name":"b","cpu":"50m","memory":"16Mi"}]`)
	if resp.StatusCode != 204 {
		t.Fatalf("code = %d", resp.StatusCode)
	}
	if _, ok := st.Get("default", "old"); ok {
		t.Error("old pod survived bulk replace")
	}
	if len(st.List("")) != 2 {
		t.Errorf("store size = %d, want 2", len(st.List("")))
	}
}

func TestBulkReplaceValidatesAtomically(t *testing.T) {
	st, ts := newTestServer(t)
	do(t, ts, "PUT", "/api/v1/pods/default/keep", `{"cpu":"1m","memory":"1Mi"}`)

	resp := do(t, ts, "PUT", "/api/v1/pods", `[
		{"namespace":"default","name":"good","cpu":"100m","memory":"32Mi"},
		{"namespace":"default","name":"bad","cpu":"nope","memory":"32Mi"}]`)
	if resp.StatusCode != 400 {
		t.Fatalf("code = %d, want 400", resp.StatusCode)
	}
	var e struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&e)
	if !strings.Contains(e.Error, "pods[1]") {
		t.Errorf("error should name the failing index: %q", e.Error)
	}
	// store untouched on validation failure
	if _, ok := st.Get("default", "keep"); !ok {
		t.Error("store was modified by a rejected bulk replace")
	}
	if _, ok := st.Get("default", "good"); ok {
		t.Error("partial apply: good pod from rejected batch is in store")
	}
}

func TestBulkReplaceRequiresNames(t *testing.T) {
	_, ts := newTestServer(t)
	resp := do(t, ts, "PUT", "/api/v1/pods", `[{"cpu":"100m","memory":"32Mi"}]`)
	if resp.StatusCode != 400 {
		t.Fatalf("code = %d, want 400", resp.StatusCode)
	}
}

func TestBulkReplaceRejectsNull(t *testing.T) {
	st, ts := newTestServer(t)
	do(t, ts, "PUT", "/api/v1/pods/default/keep", `{"cpu":"1m","memory":"1Mi"}`)

	resp := do(t, ts, "PUT", "/api/v1/pods", `null`)
	if resp.StatusCode != 400 {
		t.Fatalf("code = %d, want 400", resp.StatusCode)
	}
	var e struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&e)
	if !strings.Contains(e.Error, "array") {
		t.Errorf("error should mention array: %q", e.Error)
	}
	// store untouched on null rejection
	if _, ok := st.Get("default", "keep"); !ok {
		t.Error("store was modified by a rejected null body")
	}
	if len(st.List("")) != 1 {
		t.Errorf("store size = %d, want 1", len(st.List("")))
	}
}

func TestDelete(t *testing.T) {
	_, ts := newTestServer(t)
	do(t, ts, "PUT", "/api/v1/pods/default/web", `{"cpu":"1m","memory":"1Mi"}`)

	if resp := do(t, ts, "DELETE", "/api/v1/pods/default/web", ""); resp.StatusCode != 204 {
		t.Fatalf("delete code = %d", resp.StatusCode)
	}
	if resp := do(t, ts, "DELETE", "/api/v1/pods/default/web", ""); resp.StatusCode != 404 {
		t.Fatalf("second delete code = %d, want 404", resp.StatusCode)
	}
}

func TestClearAll(t *testing.T) {
	st, ts := newTestServer(t)
	do(t, ts, "PUT", "/api/v1/pods/default/a", `{"cpu":"1m","memory":"1Mi"}`)
	do(t, ts, "PUT", "/api/v1/pods/default/b", `{"cpu":"1m","memory":"1Mi"}`)

	if resp := do(t, ts, "DELETE", "/api/v1/pods", ""); resp.StatusCode != 204 {
		t.Fatalf("code = %d", resp.StatusCode)
	}
	if len(st.List("")) != 0 {
		t.Error("store not empty after clear")
	}
}

func TestGetDump(t *testing.T) {
	_, ts := newTestServer(t)
	do(t, ts, "PUT", "/api/v1/pods/default/web", `{"cpu":"100m","memory":"64Mi","nodeName":"node-1"}`)

	resp := do(t, ts, "GET", "/api/v1/pods", "")
	if resp.StatusCode != 200 {
		t.Fatalf("code = %d", resp.StatusCode)
	}
	var pods []PodSpec
	if err := json.NewDecoder(resp.Body).Decode(&pods); err != nil {
		t.Fatal(err)
	}
	if len(pods) != 1 || pods[0].Name != "web" || pods[0].Namespace != "default" {
		t.Fatalf("pods = %+v", pods)
	}
	if len(pods[0].Containers) != 1 || pods[0].Containers[0].CPU != "100m" {
		t.Errorf("containers = %+v", pods[0].Containers)
	}
}
