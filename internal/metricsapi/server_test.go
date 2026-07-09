package metricsapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/metrics/pkg/apis/metrics/v1beta1"

	"github.com/drcode-pl/metrics-server-mock/internal/store"
)

func newTestServer(t *testing.T) (*store.Store, *httptest.Server) {
	t.Helper()
	st := store.New()
	ts := httptest.NewServer(New(st).Handler())
	t.Cleanup(ts.Close)
	return st, ts
}

func get(t *testing.T, ts *httptest.Server, path string, out any) int {
	t.Helper()
	resp, err := http.Get(ts.URL + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
	}
	return resp.StatusCode
}

func seed(st *store.Store) {
	st.Set(store.PodMetrics{
		Namespace: "default", Name: "web", NodeName: "node-1",
		Containers: []store.ContainerMetrics{
			{Name: "app", CPU: resource.MustParse("100m"), Memory: resource.MustParse("64Mi")},
		},
	})
	st.Set(store.PodMetrics{
		Namespace: "kube-system", Name: "dns", NodeName: "node-1",
		Containers: []store.ContainerMetrics{
			{Name: "dns", CPU: resource.MustParse("50m"), Memory: resource.MustParse("32Mi")},
		},
	})
}

func TestDiscovery(t *testing.T) {
	_, ts := newTestServer(t)
	var rl metav1.APIResourceList
	if code := get(t, ts, "/apis/metrics.k8s.io/v1beta1", &rl); code != 200 {
		t.Fatalf("code = %d", code)
	}
	if rl.GroupVersion != "metrics.k8s.io/v1beta1" {
		t.Errorf("groupVersion = %q", rl.GroupVersion)
	}
	if len(rl.APIResources) != 2 {
		t.Fatalf("resources = %d, want 2 (pods, nodes)", len(rl.APIResources))
	}
	if rl.APIResources[0].Name != "pods" || !rl.APIResources[0].Namespaced {
		t.Errorf("first resource: %+v", rl.APIResources[0])
	}
	if rl.APIResources[1].Name != "nodes" || rl.APIResources[1].Namespaced {
		t.Errorf("second resource: %+v", rl.APIResources[1])
	}
}

func TestListPodsAllNamespaces(t *testing.T) {
	st, ts := newTestServer(t)
	seed(st)
	var list v1beta1.PodMetricsList
	if code := get(t, ts, "/apis/metrics.k8s.io/v1beta1/pods", &list); code != 200 {
		t.Fatalf("code = %d", code)
	}
	if list.Kind != "PodMetricsList" || list.APIVersion != "metrics.k8s.io/v1beta1" {
		t.Errorf("typemeta = %s/%s", list.APIVersion, list.Kind)
	}
	if len(list.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(list.Items))
	}
}

func TestListPodsNamespaced(t *testing.T) {
	st, ts := newTestServer(t)
	seed(st)
	var list v1beta1.PodMetricsList
	get(t, ts, "/apis/metrics.k8s.io/v1beta1/namespaces/default/pods", &list)
	if len(list.Items) != 1 || list.Items[0].Name != "web" {
		t.Fatalf("items = %+v", list.Items)
	}
	pod := list.Items[0]
	if pod.Containers[0].Usage.Cpu().String() != "100m" {
		t.Errorf("cpu = %s", pod.Containers[0].Usage.Cpu().String())
	}
	if pod.Containers[0].Usage.Memory().String() != "64Mi" {
		t.Errorf("memory = %s", pod.Containers[0].Usage.Memory().String())
	}
	if pod.Timestamp.IsZero() {
		t.Error("zero timestamp")
	}
	if pod.Window.Duration == 0 {
		t.Error("zero window")
	}
}

func TestGetPod(t *testing.T) {
	st, ts := newTestServer(t)
	seed(st)
	var pod v1beta1.PodMetrics
	if code := get(t, ts, "/apis/metrics.k8s.io/v1beta1/namespaces/default/pods/web", &pod); code != 200 {
		t.Fatalf("code = %d", code)
	}
	if pod.Kind != "PodMetrics" || pod.Name != "web" || pod.Namespace != "default" {
		t.Errorf("pod = %s %s/%s", pod.Kind, pod.Namespace, pod.Name)
	}
}

func TestGetPodNotFound(t *testing.T) {
	_, ts := newTestServer(t)
	var status metav1.Status
	if code := get(t, ts, "/apis/metrics.k8s.io/v1beta1/namespaces/default/pods/nope", &status); code != 404 {
		t.Fatalf("code = %d, want 404", code)
	}
	if status.Kind != "Status" || status.Status != metav1.StatusFailure || status.Reason != metav1.StatusReasonNotFound {
		t.Errorf("status = %+v", status)
	}
	if status.Code != 404 {
		t.Errorf("status.Code = %d", status.Code)
	}
}

func TestNodes(t *testing.T) {
	st, ts := newTestServer(t)
	seed(st)
	var list v1beta1.NodeMetricsList
	if code := get(t, ts, "/apis/metrics.k8s.io/v1beta1/nodes", &list); code != 200 {
		t.Fatalf("code = %d", code)
	}
	if list.Kind != "NodeMetricsList" {
		t.Errorf("kind = %s", list.Kind)
	}
	if len(list.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(list.Items))
	}
	// 100m + 50m, 64Mi + 32Mi
	if list.Items[0].Usage.Cpu().String() != "150m" {
		t.Errorf("node cpu = %s", list.Items[0].Usage.Cpu().String())
	}
	if list.Items[0].Usage.Memory().String() != "96Mi" {
		t.Errorf("node memory = %s", list.Items[0].Usage.Memory().String())
	}

	var node v1beta1.NodeMetrics
	if code := get(t, ts, "/apis/metrics.k8s.io/v1beta1/nodes/node-1", &node); code != 200 {
		t.Fatalf("get node code = %d", code)
	}
	if code := get(t, ts, "/apis/metrics.k8s.io/v1beta1/nodes/nope", nil); code != 404 {
		t.Fatalf("missing node code = %d, want 404", code)
	}
}

func TestEmptyListsAreValid(t *testing.T) {
	_, ts := newTestServer(t)
	var pods v1beta1.PodMetricsList
	get(t, ts, "/apis/metrics.k8s.io/v1beta1/pods", &pods)
	if pods.Items == nil {
		t.Error("items should be [] not null") // kubectl chokes on null items
	}
	var nodes v1beta1.NodeMetricsList
	get(t, ts, "/apis/metrics.k8s.io/v1beta1/nodes", &nodes)
	if nodes.Items == nil {
		t.Error("node items should be [] not null")
	}
}

func TestQueryParamsIgnored(t *testing.T) {
	st, ts := newTestServer(t)
	seed(st)
	var list v1beta1.PodMetricsList
	code := get(t, ts, "/apis/metrics.k8s.io/v1beta1/pods?labelSelector=a%3Db&timeout=10s", &list)
	if code != 200 || len(list.Items) != 2 {
		t.Fatalf("code = %d, items = %d", code, len(list.Items))
	}
}

func TestHealthAndFallback(t *testing.T) {
	_, ts := newTestServer(t)
	if code := get(t, ts, "/readyz", nil); code != 200 {
		t.Errorf("/readyz = %d", code)
	}
	if code := get(t, ts, "/livez", nil); code != 200 {
		t.Errorf("/livez = %d", code)
	}
	var status metav1.Status
	if code := get(t, ts, "/apis/something/else", &status); code != 404 {
		t.Errorf("fallback = %d, want 404", code)
	}
	if status.Kind != "Status" {
		t.Errorf("fallback body should be a Status, got %+v", status)
	}
}
