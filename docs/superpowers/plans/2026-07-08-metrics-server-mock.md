# Mock Metrics Server for KWOK — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Go server implementing `metrics.k8s.io/v1beta1` as an aggregated APIService in a kwokctl docker cluster, with an instant-effect HTTP admin API to set/replace pod metrics.

**Architecture:** One binary, two listeners: HTTPS :8443 serves the `metrics.k8s.io/v1beta1` REST paths (what the kube-aggregator forwards); HTTP :8080 is the admin API mutating a thread-safe in-memory store. Node metrics are derived by summing pod usage per `nodeName`. Deployed as a docker container on the kwok cluster network, wired in via selector-less Service + manual Endpoints + APIService with `insecureSkipTLSVerify`.

**Tech Stack:** Go 1.25, stdlib `net/http` (Go 1.22+ ServeMux patterns), `k8s.io/metrics` + `k8s.io/api` + `k8s.io/apimachinery` for wire types, kwokctl v0.8 (docker runtime), kubectl.

**Spec:** `docs/superpowers/specs/2026-07-08-metrics-server-mock-design.md`

## Global Constraints

- Module path: `github.com/drcode-pl/metrics-server-mock`
- Only k8s.io libs allowed as deps: `k8s.io/metrics`, `k8s.io/api`, `k8s.io/apimachinery`. No client-go, no k8s.io/apiserver, no web frameworks.
- Metrics API port 8443 (HTTPS, self-signed in-memory cert); admin API port 8080 (plain HTTP).
- Pods with no metrics set are absent from responses (no defaults).
- Label/field selectors ignored. No auth on either API.
- Unknown pod/node on the metrics API → Kubernetes `metav1.Status` NotFound JSON, code 404.
- Every commit message: conventional-commit style, no emoji.

## File Structure

```
go.mod, go.sum
.gitignore, .dockerignore
Dockerfile
CLAUDE.md                               (task 9)
cmd/metrics-server-mock/main.go         (task 5)
internal/store/store.go + store_test.go (task 1)
internal/tlsutil/selfsigned.go + _test  (task 2)
internal/metricsapi/server.go + _test   (task 3)
internal/adminapi/server.go + _test     (task 4)
deploy/node.yaml, deploy/pod.yaml       (task 7)
scripts/create-cluster.sh               (task 7)
scripts/delete-cluster.sh               (task 7)
scripts/integration-test.sh             (task 8)
test/integration/integration_test.go    (task 8)
```

---

### Task 1: Go module + in-memory store

**Files:**
- Create: `go.mod`, `.gitignore`
- Create: `internal/store/store.go`
- Test: `internal/store/store_test.go`

**Interfaces:**
- Produces (used by tasks 3, 4, 5):

```go
package store // github.com/drcode-pl/metrics-server-mock/internal/store

type ContainerMetrics struct {
    Name   string
    CPU    resource.Quantity
    Memory resource.Quantity
}
type PodMetrics struct {
    Namespace  string
    Name       string
    NodeName   string
    Containers []ContainerMetrics
    Timestamp  time.Time // stamped by Set/ReplaceAll, callers don't set it
}
type NodeMetrics struct {
    Name   string
    CPU    resource.Quantity
    Memory resource.Quantity
}
func New() *Store
func (s *Store) Set(pm PodMetrics)
func (s *Store) ReplaceAll(pods []PodMetrics)
func (s *Store) Delete(namespace, name string) bool
func (s *Store) Clear()
func (s *Store) Get(namespace, name string) (PodMetrics, bool)
func (s *Store) List(namespace string) []PodMetrics // "" = all namespaces; sorted by ns, then name
func (s *Store) ListNodes() []NodeMetrics           // derived: sum of pod usage per NodeName; sorted by name
func (s *Store) GetNode(name string) (NodeMetrics, bool)
```

- [ ] **Step 1: Init module and deps**

```bash
cd /Users/rusnak/projects/metrics-server-mock
go mod init github.com/drcode-pl/metrics-server-mock
go get k8s.io/apimachinery@latest k8s.io/api@latest k8s.io/metrics@latest
```

Expected: `go.mod` created, deps resolve without error. (`k8s.io/api`/`k8s.io/metrics` are used from task 3 on; fetching now keeps go.sum churn out of later tasks.)

- [ ] **Step 2: Write `.gitignore`**

```gitignore
metrics-server-mock
*.test
```

- [ ] **Step 3: Write the failing store test**

Create `internal/store/store_test.go`:

```go
package store

import (
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"
)

func q(s string) resource.Quantity { return resource.MustParse(s) }

func pod(ns, name, node, cpu, mem string) PodMetrics {
	return PodMetrics{
		Namespace: ns, Name: name, NodeName: node,
		Containers: []ContainerMetrics{{Name: name, CPU: q(cpu), Memory: q(mem)}},
	}
}

func TestSetAndGet(t *testing.T) {
	s := New()
	s.Set(pod("default", "web", "node-1", "100m", "64Mi"))

	got, ok := s.Get("default", "web")
	if !ok {
		t.Fatal("pod not found after Set")
	}
	if got.Containers[0].CPU.String() != "100m" {
		t.Errorf("cpu = %s, want 100m", got.Containers[0].CPU.String())
	}
	if got.Timestamp.IsZero() {
		t.Error("timestamp not stamped by Set")
	}
	if _, ok := s.Get("default", "missing"); ok {
		t.Error("Get returned ok for missing pod")
	}
}

func TestSetOverwrites(t *testing.T) {
	s := New()
	s.Set(pod("default", "web", "node-1", "100m", "64Mi"))
	s.Set(pod("default", "web", "node-1", "200m", "64Mi"))

	got, _ := s.Get("default", "web")
	if got.Containers[0].CPU.String() != "200m" {
		t.Errorf("cpu = %s, want 200m after overwrite", got.Containers[0].CPU.String())
	}
	if len(s.List("")) != 1 {
		t.Errorf("len = %d, want 1 after overwrite", len(s.List("")))
	}
}

func TestListFiltersAndSorts(t *testing.T) {
	s := New()
	s.Set(pod("kube-system", "b", "", "1m", "1Mi"))
	s.Set(pod("default", "z", "", "1m", "1Mi"))
	s.Set(pod("default", "a", "", "1m", "1Mi"))

	all := s.List("")
	if len(all) != 3 {
		t.Fatalf("List(\"\") len = %d, want 3", len(all))
	}
	// sorted by namespace, then name
	if all[0].Name != "a" || all[1].Name != "z" || all[2].Name != "b" {
		t.Errorf("wrong order: %s, %s, %s", all[0].Name, all[1].Name, all[2].Name)
	}

	def := s.List("default")
	if len(def) != 2 {
		t.Errorf("List(default) len = %d, want 2", len(def))
	}
}

func TestReplaceAll(t *testing.T) {
	s := New()
	s.Set(pod("default", "old", "", "1m", "1Mi"))
	s.ReplaceAll([]PodMetrics{
		pod("default", "new-1", "", "1m", "1Mi"),
		pod("default", "new-2", "", "1m", "1Mi"),
	})

	if _, ok := s.Get("default", "old"); ok {
		t.Error("old pod survived ReplaceAll")
	}
	if len(s.List("")) != 2 {
		t.Errorf("len = %d, want 2", len(s.List("")))
	}
	got, _ := s.Get("default", "new-1")
	if got.Timestamp.IsZero() {
		t.Error("timestamp not stamped by ReplaceAll")
	}
}

func TestDeleteAndClear(t *testing.T) {
	s := New()
	s.Set(pod("default", "web", "", "1m", "1Mi"))

	if !s.Delete("default", "web") {
		t.Error("Delete returned false for existing pod")
	}
	if s.Delete("default", "web") {
		t.Error("Delete returned true for missing pod")
	}

	s.Set(pod("default", "web", "", "1m", "1Mi"))
	s.Clear()
	if len(s.List("")) != 0 {
		t.Error("store not empty after Clear")
	}
}

func TestNodeAggregation(t *testing.T) {
	s := New()
	s.Set(pod("default", "a", "node-1", "100m", "32Mi"))
	s.Set(pod("default", "b", "node-1", "200m", "64Mi"))
	s.Set(pod("default", "c", "node-2", "50m", "16Mi"))
	s.Set(pod("default", "d", "", "999m", "999Mi")) // no node: excluded

	nodes := s.ListNodes()
	if len(nodes) != 2 {
		t.Fatalf("len(nodes) = %d, want 2", len(nodes))
	}
	if nodes[0].Name != "node-1" || nodes[1].Name != "node-2" {
		t.Errorf("wrong order: %s, %s", nodes[0].Name, nodes[1].Name)
	}
	if nodes[0].CPU.String() != "300m" {
		t.Errorf("node-1 cpu = %s, want 300m", nodes[0].CPU.String())
	}
	if nodes[0].Memory.String() != "96Mi" {
		t.Errorf("node-1 memory = %s, want 96Mi", nodes[0].Memory.String())
	}

	n1, ok := s.GetNode("node-1")
	if !ok || n1.CPU.String() != "300m" {
		t.Errorf("GetNode(node-1) = %v, %v", n1, ok)
	}
	if _, ok := s.GetNode("missing"); ok {
		t.Error("GetNode returned ok for missing node")
	}
}

func TestMultiContainerPod(t *testing.T) {
	s := New()
	s.Set(PodMetrics{
		Namespace: "default", Name: "multi", NodeName: "node-1",
		Containers: []ContainerMetrics{
			{Name: "app", CPU: q("100m"), Memory: q("32Mi")},
			{Name: "sidecar", CPU: q("50m"), Memory: q("16Mi")},
		},
	})
	n, _ := s.GetNode("node-1")
	if n.CPU.String() != "150m" {
		t.Errorf("node cpu = %s, want 150m (sum of containers)", n.CPU.String())
	}
}
```

- [ ] **Step 4: Run test to verify it fails**

Run: `go test ./internal/store/`
Expected: FAIL — compile error, `store.go` doesn't exist.

- [ ] **Step 5: Implement the store**

Create `internal/store/store.go`:

```go
// Package store holds mock pod metrics in memory. Node metrics are not
// stored; they are derived by summing pod usage per node.
package store

import (
	"sort"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
)

type ContainerMetrics struct {
	Name   string
	CPU    resource.Quantity
	Memory resource.Quantity
}

type PodMetrics struct {
	Namespace  string
	Name       string
	NodeName   string
	Containers []ContainerMetrics
	Timestamp  time.Time
}

type NodeMetrics struct {
	Name   string
	CPU    resource.Quantity
	Memory resource.Quantity
}

type Store struct {
	mu   sync.RWMutex
	pods map[string]PodMetrics
}

func New() *Store {
	return &Store{pods: map[string]PodMetrics{}}
}

func key(namespace, name string) string { return namespace + "/" + name }

func (s *Store) Set(pm PodMetrics) {
	pm.Timestamp = time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pods[key(pm.Namespace, pm.Name)] = pm
}

func (s *Store) ReplaceAll(pods []PodMetrics) {
	now := time.Now()
	m := make(map[string]PodMetrics, len(pods))
	for _, pm := range pods {
		pm.Timestamp = now
		m[key(pm.Namespace, pm.Name)] = pm
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pods = m
}

func (s *Store) Delete(namespace, name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(namespace, name)
	_, ok := s.pods[k]
	delete(s.pods, k)
	return ok
}

func (s *Store) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pods = map[string]PodMetrics{}
}

func (s *Store) Get(namespace, name string) (PodMetrics, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	pm, ok := s.pods[key(namespace, name)]
	return pm, ok
}

func (s *Store) List(namespace string) []PodMetrics {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []PodMetrics{}
	for _, pm := range s.pods {
		if namespace == "" || pm.Namespace == namespace {
			out = append(out, pm)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func (s *Store) ListNodes() []NodeMetrics {
	s.mu.RLock()
	defer s.mu.RUnlock()
	agg := map[string]*NodeMetrics{}
	for _, pm := range s.pods {
		if pm.NodeName == "" {
			continue
		}
		nm, ok := agg[pm.NodeName]
		if !ok {
			nm = &NodeMetrics{Name: pm.NodeName}
			agg[pm.NodeName] = nm
		}
		for _, c := range pm.Containers {
			nm.CPU.Add(c.CPU)
			nm.Memory.Add(c.Memory)
		}
	}
	out := make([]NodeMetrics, 0, len(agg))
	for _, nm := range agg {
		out = append(out, *nm)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (s *Store) GetNode(name string) (NodeMetrics, bool) {
	for _, nm := range s.ListNodes() {
		if nm.Name == name {
			return nm, true
		}
	}
	return NodeMetrics{}, false
}
```

- [ ] **Step 6: Run tests to verify they pass**

Run: `go test ./internal/store/`
Expected: `ok  github.com/drcode-pl/metrics-server-mock/internal/store`

- [ ] **Step 7: Commit**

```bash
git add go.mod go.sum .gitignore internal/store/
git commit -m "feat: in-memory pod metrics store with derived node aggregation"
```

---

### Task 2: Self-signed TLS certificate

**Files:**
- Create: `internal/tlsutil/selfsigned.go`
- Test: `internal/tlsutil/selfsigned_test.go`

**Interfaces:**
- Produces (used by task 5): `func SelfSignedCert() (tls.Certificate, error)` in package `tlsutil` — in-memory cert, never written to disk. The APIService uses `insecureSkipTLSVerify: true`, so only a successful handshake matters, not the identity.

- [ ] **Step 1: Write the failing test**

Create `internal/tlsutil/selfsigned_test.go`:

```go
package tlsutil

import (
	"crypto/x509"
	"testing"
	"time"
)

func TestSelfSignedCert(t *testing.T) {
	cert, err := SelfSignedCert()
	if err != nil {
		t.Fatalf("SelfSignedCert: %v", err)
	}
	if len(cert.Certificate) == 0 {
		t.Fatal("no DER blocks in certificate")
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatalf("parse leaf: %v", err)
	}
	if leaf.Subject.CommonName != "metrics-server-mock" {
		t.Errorf("CN = %q", leaf.Subject.CommonName)
	}
	if time.Now().After(leaf.NotAfter) {
		t.Error("certificate already expired")
	}
	hasServerAuth := false
	for _, u := range leaf.ExtKeyUsage {
		if u == x509.ExtKeyUsageServerAuth {
			hasServerAuth = true
		}
	}
	if !hasServerAuth {
		t.Error("missing ServerAuth ext key usage")
	}
	if cert.PrivateKey == nil {
		t.Error("missing private key")
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/tlsutil/`
Expected: FAIL — `SelfSignedCert` undefined.

- [ ] **Step 3: Implement**

Create `internal/tlsutil/selfsigned.go`:

```go
// Package tlsutil generates the in-memory serving certificate for the
// metrics API. The APIService registration uses insecureSkipTLSVerify,
// so the cert only needs to complete a TLS handshake.
package tlsutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"time"
)

func SelfSignedCert() (tls.Certificate, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "metrics-server-mock"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(10 * 365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: []string{
			"metrics-server-mock",
			"metrics-server-mock.kube-system.svc",
			"localhost",
		},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}, nil
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/tlsutil/`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/tlsutil/
git commit -m "feat: in-memory self-signed serving certificate"
```

---

### Task 3: metrics.k8s.io API server

**Files:**
- Create: `internal/metricsapi/server.go`
- Test: `internal/metricsapi/server_test.go`

**Interfaces:**
- Consumes: `store.Store` (task 1).
- Produces (used by task 5): package `metricsapi` with `func New(s *store.Store) *Server` and `func (s *Server) Handler() http.Handler`.

Routes served (exactly what the kube-aggregator forwards):

| Route | Response |
|---|---|
| `GET /apis/metrics.k8s.io/v1beta1` | `metav1.APIResourceList` (discovery) |
| `GET /apis/metrics.k8s.io/v1beta1/pods` | `v1beta1.PodMetricsList`, all namespaces |
| `GET /apis/metrics.k8s.io/v1beta1/namespaces/{namespace}/pods` | list for one namespace |
| `GET /apis/metrics.k8s.io/v1beta1/namespaces/{namespace}/pods/{name}` | single `v1beta1.PodMetrics` or 404 Status |
| `GET /apis/metrics.k8s.io/v1beta1/nodes` | `v1beta1.NodeMetricsList` (derived) |
| `GET /apis/metrics.k8s.io/v1beta1/nodes/{name}` | single or 404 Status |
| `GET /readyz`, `GET /livez` | `200 ok` |
| anything else | 404 `metav1.Status` JSON |

- [ ] **Step 1: Write the failing test**

Create `internal/metricsapi/server_test.go`:

```go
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
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/metricsapi/`
Expected: FAIL — package doesn't compile, `New` undefined.

- [ ] **Step 3: Implement**

Create `internal/metricsapi/server.go`:

```go
// Package metricsapi implements the subset of the metrics.k8s.io/v1beta1
// REST API that the kube-aggregator forwards and kubectl top consumes.
package metricsapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/metrics/pkg/apis/metrics/v1beta1"

	"github.com/drcode-pl/metrics-server-mock/internal/store"
)

const (
	groupVersion = "metrics.k8s.io/v1beta1"
	basePath     = "/apis/metrics.k8s.io/v1beta1"
	// window is cosmetic: consumers display it but nothing depends on it.
	window = 10 * time.Second
)

type Server struct {
	store *store.Store
}

func New(s *store.Store) *Server { return &Server{store: s} }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+basePath, s.handleDiscovery)
	mux.HandleFunc("GET "+basePath+"/pods", s.handleListPods)
	mux.HandleFunc("GET "+basePath+"/namespaces/{namespace}/pods", s.handleListPods)
	mux.HandleFunc("GET "+basePath+"/namespaces/{namespace}/pods/{name}", s.handleGetPod)
	mux.HandleFunc("GET "+basePath+"/nodes", s.handleListNodes)
	mux.HandleFunc("GET "+basePath+"/nodes/{name}", s.handleGetNode)
	mux.HandleFunc("GET /readyz", handleOK)
	mux.HandleFunc("GET /livez", handleOK)
	mux.HandleFunc("/", s.handleFallback)
	return mux
}

func (s *Server) handleDiscovery(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, metav1.APIResourceList{
		TypeMeta:     metav1.TypeMeta{Kind: "APIResourceList", APIVersion: "v1"},
		GroupVersion: groupVersion,
		APIResources: []metav1.APIResource{
			{Name: "pods", SingularName: "pod", Namespaced: true, Kind: "PodMetrics", Verbs: []string{"get", "list"}},
			{Name: "nodes", SingularName: "node", Namespaced: false, Kind: "NodeMetrics", Verbs: []string{"get", "list"}},
		},
	})
}

func (s *Server) handleListPods(w http.ResponseWriter, r *http.Request) {
	items := []v1beta1.PodMetrics{}
	for _, pm := range s.store.List(r.PathValue("namespace")) {
		items = append(items, toPodMetrics(pm))
	}
	writeJSON(w, http.StatusOK, v1beta1.PodMetricsList{
		TypeMeta: metav1.TypeMeta{Kind: "PodMetricsList", APIVersion: groupVersion},
		Items:    items,
	})
}

func (s *Server) handleGetPod(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	pm, ok := s.store.Get(ns, name)
	if !ok {
		writeNotFound(w, "PodMetrics", name)
		return
	}
	writeJSON(w, http.StatusOK, toPodMetrics(pm))
}

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	items := []v1beta1.NodeMetrics{}
	for _, nm := range s.store.ListNodes() {
		items = append(items, toNodeMetrics(nm))
	}
	writeJSON(w, http.StatusOK, v1beta1.NodeMetricsList{
		TypeMeta: metav1.TypeMeta{Kind: "NodeMetricsList", APIVersion: groupVersion},
		Items:    items,
	})
}

func (s *Server) handleGetNode(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	nm, ok := s.store.GetNode(name)
	if !ok {
		writeNotFound(w, "NodeMetrics", name)
		return
	}
	writeJSON(w, http.StatusOK, toNodeMetrics(nm))
}

func handleOK(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

func (s *Server) handleFallback(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusNotFound, metav1.Status{
		TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"},
		Status:   metav1.StatusFailure,
		Message:  fmt.Sprintf("the server could not find the requested resource %q", r.URL.Path),
		Reason:   metav1.StatusReasonNotFound,
		Code:     http.StatusNotFound,
	})
}

func toPodMetrics(pm store.PodMetrics) v1beta1.PodMetrics {
	containers := make([]v1beta1.ContainerMetrics, 0, len(pm.Containers))
	for _, c := range pm.Containers {
		containers = append(containers, v1beta1.ContainerMetrics{
			Name:  c.Name,
			Usage: corev1.ResourceList{corev1.ResourceCPU: c.CPU, corev1.ResourceMemory: c.Memory},
		})
	}
	return v1beta1.PodMetrics{
		TypeMeta: metav1.TypeMeta{Kind: "PodMetrics", APIVersion: groupVersion},
		ObjectMeta: metav1.ObjectMeta{
			Name:              pm.Name,
			Namespace:         pm.Namespace,
			CreationTimestamp: metav1.NewTime(pm.Timestamp),
		},
		Timestamp:  metav1.NewTime(pm.Timestamp),
		Window:     metav1.Duration{Duration: window},
		Containers: containers,
	}
}

func toNodeMetrics(nm store.NodeMetrics) v1beta1.NodeMetrics {
	return v1beta1.NodeMetrics{
		TypeMeta:   metav1.TypeMeta{Kind: "NodeMetrics", APIVersion: groupVersion},
		ObjectMeta: metav1.ObjectMeta{Name: nm.Name},
		Timestamp:  metav1.NewTime(time.Now()),
		Window:     metav1.Duration{Duration: window},
		Usage:      corev1.ResourceList{corev1.ResourceCPU: nm.CPU, corev1.ResourceMemory: nm.Memory},
	}
}

func writeNotFound(w http.ResponseWriter, kind, name string) {
	writeJSON(w, http.StatusNotFound, metav1.Status{
		TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"},
		Status:   metav1.StatusFailure,
		Message:  fmt.Sprintf("%s.metrics.k8s.io %q not found", kind, name),
		Reason:   metav1.StatusReasonNotFound,
		Details:  &metav1.StatusDetails{Group: "metrics.k8s.io", Kind: kind, Name: name},
		Code:     http.StatusNotFound,
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/metricsapi/`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/metricsapi/
git commit -m "feat: metrics.k8s.io/v1beta1 API handlers"
```

---

### Task 4: Admin API

**Files:**
- Create: `internal/adminapi/server.go`
- Test: `internal/adminapi/server_test.go`

**Interfaces:**
- Consumes: `store.Store` (task 1).
- Produces (used by task 5): package `adminapi` with `func New(s *store.Store) *Server`, `func (s *Server) Handler() http.Handler`.

Routes:

| Route | Body | Response |
|---|---|---|
| `PUT /api/v1/pods/{namespace}/{name}` | single `PodSpec` (namespace/name from path) | 204 |
| `PUT /api/v1/pods` | JSON array of `PodSpec` — replaces the whole store | 204 |
| `DELETE /api/v1/pods/{namespace}/{name}` | — | 204, or 404 if absent |
| `DELETE /api/v1/pods` | — | 204 (clears all) |
| `GET /api/v1/pods` | — | 200, JSON array of `PodSpec` (containers always populated) |

Wire type (also the documented public admin contract):

```go
type ContainerSpec struct {
	Name   string `json:"name"`
	CPU    string `json:"cpu"`    // Kubernetes quantity, e.g. "100m"
	Memory string `json:"memory"` // e.g. "64Mi"
}
type PodSpec struct {
	Namespace  string          `json:"namespace,omitempty"`
	Name       string          `json:"name,omitempty"`
	NodeName   string          `json:"nodeName,omitempty"`
	CPU        string          `json:"cpu,omitempty"`
	Memory     string          `json:"memory,omitempty"`
	Containers []ContainerSpec `json:"containers,omitempty"`
}
```

Semantics: if `containers` is empty, synthesize one container named after the pod from top-level `cpu`/`memory`. If `containers` is present, it wins and top-level `cpu`/`memory` are ignored. Errors are `400` with body `{"error":"<message naming the field>"}`.

- [ ] **Step 1: Write the failing test**

Create `internal/adminapi/server_test.go`:

```go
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
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/adminapi/`
Expected: FAIL — package doesn't compile.

- [ ] **Step 3: Implement**

Create `internal/adminapi/server.go`:

```go
// Package adminapi is the plain-HTTP control plane of the mock: it mutates
// the store that the metrics API serves. No auth — it runs on a private
// docker network with only the admin port published.
package adminapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/drcode-pl/metrics-server-mock/internal/store"
)

type ContainerSpec struct {
	Name   string `json:"name"`
	CPU    string `json:"cpu"`
	Memory string `json:"memory"`
}

type PodSpec struct {
	Namespace  string          `json:"namespace,omitempty"`
	Name       string          `json:"name,omitempty"`
	NodeName   string          `json:"nodeName,omitempty"`
	CPU        string          `json:"cpu,omitempty"`
	Memory     string          `json:"memory,omitempty"`
	Containers []ContainerSpec `json:"containers,omitempty"`
}

type Server struct {
	store *store.Store
}

func New(s *store.Store) *Server { return &Server{store: s} }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/v1/pods/{namespace}/{name}", s.handleSetPod)
	mux.HandleFunc("PUT /api/v1/pods", s.handleBulkReplace)
	mux.HandleFunc("DELETE /api/v1/pods/{namespace}/{name}", s.handleDeletePod)
	mux.HandleFunc("DELETE /api/v1/pods", s.handleClear)
	mux.HandleFunc("GET /api/v1/pods", s.handleDump)
	return mux
}

func (s *Server) handleSetPod(w http.ResponseWriter, r *http.Request) {
	var spec PodSpec
	if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON: %v", err))
		return
	}
	pm, err := toStorePod(r.PathValue("namespace"), r.PathValue("name"), spec)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.store.Set(pm)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleBulkReplace(w http.ResponseWriter, r *http.Request) {
	var specs []PodSpec
	if err := json.NewDecoder(r.Body).Decode(&specs); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON: %v", err))
		return
	}
	pods := make([]store.PodMetrics, 0, len(specs))
	for i, spec := range specs {
		pm, err := toStorePod(spec.Namespace, spec.Name, spec)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("pods[%d]: %v", i, err))
			return
		}
		pods = append(pods, pm)
	}
	s.store.ReplaceAll(pods)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeletePod(w http.ResponseWriter, r *http.Request) {
	if !s.store.Delete(r.PathValue("namespace"), r.PathValue("name")) {
		writeError(w, http.StatusNotFound, "pod metrics not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleClear(w http.ResponseWriter, r *http.Request) {
	s.store.Clear()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDump(w http.ResponseWriter, r *http.Request) {
	pods := []PodSpec{}
	for _, pm := range s.store.List("") {
		pods = append(pods, fromStorePod(pm))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(pods)
}

func toStorePod(namespace, name string, spec PodSpec) (store.PodMetrics, error) {
	if namespace == "" || name == "" {
		return store.PodMetrics{}, errors.New("namespace and name are required")
	}
	pm := store.PodMetrics{Namespace: namespace, Name: name, NodeName: spec.NodeName}
	containers := spec.Containers
	if len(containers) == 0 {
		containers = []ContainerSpec{{Name: name, CPU: spec.CPU, Memory: spec.Memory}}
	}
	for i, c := range containers {
		if c.Name == "" {
			return store.PodMetrics{}, fmt.Errorf("containers[%d].name is required", i)
		}
		cpu, err := resource.ParseQuantity(c.CPU)
		if err != nil {
			return store.PodMetrics{}, fmt.Errorf("container %q: invalid cpu %q: %v", c.Name, c.CPU, err)
		}
		mem, err := resource.ParseQuantity(c.Memory)
		if err != nil {
			return store.PodMetrics{}, fmt.Errorf("container %q: invalid memory %q: %v", c.Name, c.Memory, err)
		}
		pm.Containers = append(pm.Containers, store.ContainerMetrics{Name: c.Name, CPU: cpu, Memory: mem})
	}
	return pm, nil
}

func fromStorePod(pm store.PodMetrics) PodSpec {
	spec := PodSpec{Namespace: pm.Namespace, Name: pm.Name, NodeName: pm.NodeName}
	for _, c := range pm.Containers {
		spec.Containers = append(spec.Containers, ContainerSpec{
			Name: c.Name, CPU: c.CPU.String(), Memory: c.Memory.String(),
		})
	}
	return spec
}

func writeError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/adminapi/`
Expected: PASS. Note `TestPutSinglePod` checks that a bare `{"cpu":"100m","memory":"64Mi"}` synthesizes container name = pod name; `toStorePod` handles it via the `len(containers) == 0` branch.

- [ ] **Step 5: Run everything**

Run: `go test ./...`
Expected: all packages PASS.

- [ ] **Step 6: Commit**

```bash
git add internal/adminapi/
git commit -m "feat: admin API for setting, bulk-replacing and deleting pod metrics"
```

---

### Task 5: main.go wiring

**Files:**
- Create: `cmd/metrics-server-mock/main.go`

**Interfaces:**
- Consumes: `store.New()`, `metricsapi.New(st).Handler()`, `adminapi.New(st).Handler()`, `tlsutil.SelfSignedCert()`.
- Produces: binary `metrics-server-mock` with flags `--metrics-addr` (default `:8443`) and `--admin-addr` (default `:8080`).

- [ ] **Step 1: Implement main**

Create `cmd/metrics-server-mock/main.go`:

```go
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/drcode-pl/metrics-server-mock/internal/adminapi"
	"github.com/drcode-pl/metrics-server-mock/internal/metricsapi"
	"github.com/drcode-pl/metrics-server-mock/internal/store"
	"github.com/drcode-pl/metrics-server-mock/internal/tlsutil"
)

func main() {
	metricsAddr := flag.String("metrics-addr", ":8443", "HTTPS listen address for the metrics.k8s.io API")
	adminAddr := flag.String("admin-addr", ":8080", "HTTP listen address for the admin API")
	flag.Parse()

	st := store.New()

	cert, err := tlsutil.SelfSignedCert()
	if err != nil {
		log.Fatalf("generate TLS certificate: %v", err)
	}

	metricsSrv := &http.Server{
		Addr:      *metricsAddr,
		Handler:   metricsapi.New(st).Handler(),
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}},
	}
	adminSrv := &http.Server{
		Addr:    *adminAddr,
		Handler: adminapi.New(st).Handler(),
	}

	errCh := make(chan error, 2)
	go func() { errCh <- metricsSrv.ListenAndServeTLS("", "") }()
	go func() { errCh <- adminSrv.ListenAndServe() }()
	log.Printf("metrics API (HTTPS) on %s, admin API (HTTP) on %s", *metricsAddr, *adminAddr)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server error: %v", err)
		}
	case sig := <-stop:
		log.Printf("received %s, shutting down", sig)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = metricsSrv.Shutdown(ctx)
	_ = adminSrv.Shutdown(ctx)
}
```

- [ ] **Step 2: Build and smoke-test manually**

```bash
go build -o metrics-server-mock ./cmd/metrics-server-mock
./metrics-server-mock --metrics-addr=:18443 --admin-addr=:18081 &
sleep 1
curl -s -X PUT localhost:18081/api/v1/pods/default/web \
  -d '{"cpu":"100m","memory":"64Mi","nodeName":"node-1"}' -w '%{http_code}\n'
curl -sk https://localhost:18443/apis/metrics.k8s.io/v1beta1/namespaces/default/pods/web
curl -sk https://localhost:18443/apis/metrics.k8s.io/v1beta1/nodes
kill %1
rm metrics-server-mock
```

Expected: `204`; PodMetrics JSON with `"cpu":"100m"`; NodeMetricsList with node-1 usage. (`-k` because the cert is self-signed.)

- [ ] **Step 3: Commit**

```bash
git add cmd/
git commit -m "feat: main wiring HTTPS metrics API and HTTP admin API"
```

---

### Task 6: Dockerfile

**Files:**
- Create: `Dockerfile`, `.dockerignore`

- [ ] **Step 1: Write `.dockerignore`**

```
.git
docs
scripts
test
deploy
*.md
metrics-server-mock
```

- [ ] **Step 2: Write `Dockerfile`**

```dockerfile
FROM golang:1.25 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /metrics-server-mock ./cmd/metrics-server-mock

FROM gcr.io/distroless/static:nonroot
COPY --from=build /metrics-server-mock /metrics-server-mock
EXPOSE 8443 8080
ENTRYPOINT ["/metrics-server-mock"]
```

- [ ] **Step 3: Build and smoke-test the image**

```bash
docker build -t metrics-server-mock:latest .
docker run -d --name msm-smoke -p 28080:8080 -p 28443:8443 metrics-server-mock:latest
sleep 1
curl -s -X PUT localhost:28080/api/v1/pods/default/web -d '{"cpu":"100m","memory":"64Mi"}' -w '%{http_code}\n'
curl -sk https://localhost:28443/apis/metrics.k8s.io/v1beta1/pods
docker rm -f msm-smoke
```

Expected: build succeeds, `204`, PodMetricsList JSON with one item.

- [ ] **Step 4: Commit**

```bash
git add Dockerfile .dockerignore
git commit -m "feat: multi-stage docker image"
```

---

### Task 7: Cluster scripts + fake node/pod manifests

**Files:**
- Create: `scripts/create-cluster.sh`, `scripts/delete-cluster.sh`
- Create: `deploy/node.yaml`, `deploy/pod.yaml`

**Interfaces:**
- Produces (used by task 8): `scripts/create-cluster.sh <cluster-name>` — creates kwok cluster `<name>` (kubectl context `kwok-<name>`), builds+runs the mock container `metrics-server-mock-<name>` on network `kwok-<name>` with admin API published on host port `$ADMIN_PORT` (default 18080), registers the APIService and waits for it to be Available. `scripts/delete-cluster.sh <cluster-name>` — tears everything down, never fails on missing pieces.

Background for the implementer: kwokctl's docker runtime puts all cluster components on a docker network named `kwok-<cluster>`. The kube-apiserver resolves aggregated APIServices through Service → Endpoints; with a selector-less Service and hand-written Endpoints pointing at the mock container's IP on that network, the apiserver dials the container directly. `insecureSkipTLSVerify: true` because the mock serves a self-signed cert.

- [ ] **Step 1: Write `deploy/node.yaml`** (standard kwok fake node)

```yaml
apiVersion: v1
kind: Node
metadata:
  annotations:
    node.alpha.kubernetes.io/ttl: "0"
    kwok.x-k8s.io/node: fake
  labels:
    kubernetes.io/arch: amd64
    kubernetes.io/hostname: node-1
    kubernetes.io/os: linux
    node-role.kubernetes.io/agent: ""
    type: kwok
  name: node-1
spec:
  taints:
    - effect: NoSchedule
      key: kwok.x-k8s.io/node
      value: fake
status:
  allocatable:
    cpu: "32"
    memory: 256Gi
    pods: "110"
  capacity:
    cpu: "32"
    memory: 256Gi
    pods: "110"
  nodeInfo:
    architecture: amd64
    kubeletVersion: fake
    kubeProxyVersion: fake
    operatingSystem: linux
```

- [ ] **Step 2: Write `deploy/pod.yaml`** (fake pod pinned to node-1; `nodeName` bypasses scheduling, kwok marks it Running)

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: test-pod
  namespace: default
spec:
  nodeName: node-1
  tolerations:
    - key: kwok.x-k8s.io/node
      operator: Exists
      effect: NoSchedule
  containers:
    - name: app
      image: nginx:latest
```

- [ ] **Step 3: Write `scripts/create-cluster.sh`**

```bash
#!/usr/bin/env bash
# Creates a kwok cluster with the mock metrics server registered as the
# metrics.k8s.io APIService. Usage: create-cluster.sh [cluster-name]
# Env: ADMIN_PORT — host port for the mock's admin API (default 18080).
set -euo pipefail

CLUSTER="${1:-mock}"
ADMIN_PORT="${ADMIN_PORT:-18080}"
IMAGE="metrics-server-mock:latest"
CONTAINER="metrics-server-mock-${CLUSTER}"
CONTEXT="kwok-${CLUSTER}"
NETWORK="kwok-${CLUSTER}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

docker build -t "${IMAGE}" "${ROOT}"

kwokctl create cluster --name "${CLUSTER}" --runtime docker --wait 120s

docker rm -f "${CONTAINER}" >/dev/null 2>&1 || true
docker run -d --name "${CONTAINER}" --network "${NETWORK}" \
  -p "${ADMIN_PORT}:8080" "${IMAGE}" >/dev/null

IP="$(docker inspect -f "{{(index .NetworkSettings.Networks \"${NETWORK}\").IPAddress}}" "${CONTAINER}")"
echo "mock metrics server on ${NETWORK} at ${IP}, admin API on host port ${ADMIN_PORT}"

kubectl --context "${CONTEXT}" apply -f - <<EOF
apiVersion: v1
kind: Service
metadata:
  name: metrics-server-mock
  namespace: kube-system
spec:
  ports:
    - port: 443
      targetPort: 8443
---
apiVersion: v1
kind: Endpoints
metadata:
  name: metrics-server-mock
  namespace: kube-system
subsets:
  - addresses:
      - ip: ${IP}
    ports:
      - port: 8443
---
apiVersion: apiregistration.k8s.io/v1
kind: APIService
metadata:
  name: v1beta1.metrics.k8s.io
spec:
  group: metrics.k8s.io
  version: v1beta1
  service:
    name: metrics-server-mock
    namespace: kube-system
    port: 443
  insecureSkipTLSVerify: true
  groupPriorityMinimum: 100
  versionPriority: 100
EOF

kubectl --context "${CONTEXT}" wait --for=condition=Available \
  "apiservice/v1beta1.metrics.k8s.io" --timeout=120s

echo "cluster ${CLUSTER} ready"
```

- [ ] **Step 4: Write `scripts/delete-cluster.sh`**

```bash
#!/usr/bin/env bash
# Tears down a cluster created by create-cluster.sh. Never fails on
# already-deleted pieces. Usage: delete-cluster.sh [cluster-name]
set -uo pipefail

CLUSTER="${1:-mock}"
docker rm -f "metrics-server-mock-${CLUSTER}" >/dev/null 2>&1 || true
kwokctl delete cluster --name "${CLUSTER}" || true
```

- [ ] **Step 5: Make executable, syntax-check**

```bash
chmod +x scripts/create-cluster.sh scripts/delete-cluster.sh
bash -n scripts/create-cluster.sh && bash -n scripts/delete-cluster.sh && echo OK
```

Expected: `OK`.

- [ ] **Step 6: Manual end-to-end smoke test**

```bash
scripts/create-cluster.sh smoke
kubectl --context kwok-smoke apply -f deploy/node.yaml -f deploy/pod.yaml
curl -s -X PUT localhost:18080/api/v1/pods/default/test-pod \
  -d '{"cpu":"123m","memory":"64Mi","nodeName":"node-1"}' -w '%{http_code}\n'
kubectl --context kwok-smoke top pod
kubectl --context kwok-smoke top node
scripts/delete-cluster.sh smoke
```

Expected: APIService becomes Available; `top pod` shows `test-pod 123m 64Mi`; `top node` shows node-1 with `123m` / `64Mi`. If the APIService never becomes Available, debug before proceeding: `kubectl --context kwok-smoke get apiservice v1beta1.metrics.k8s.io -o yaml` (condition message says why) and `docker logs metrics-server-mock-smoke`.

- [ ] **Step 7: Commit**

```bash
git add scripts/ deploy/
git commit -m "feat: kwok cluster scripts and APIService wiring"
```

---

### Task 8: Integration test

**Files:**
- Create: `test/integration/integration_test.go`
- Create: `scripts/integration-test.sh`

**Interfaces:**
- Consumes: `scripts/create-cluster.sh` / `scripts/delete-cluster.sh` (task 7), admin API contract (task 4), `deploy/*.yaml` (task 7).
- Build tag `integration` keeps this out of `go test ./...`.

Cluster name `msm-itest`, kubectl context `kwok-msm-itest`, admin API on host port 18080. Stages run in order inside one test function (each depends on the previous store state).

- [ ] **Step 1: Write `test/integration/integration_test.go`**

```go
//go:build integration

// Integration test: real kwokctl cluster, mock registered as the
// metrics.k8s.io APIService, assertions via kubectl top.
package integration

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	clusterName = "msm-itest"
	kubeContext = "kwok-" + clusterName
	adminBase   = "http://localhost:18080"
)

var repoRoot string

func TestMain(m *testing.M) {
	var err error
	repoRoot, err = filepath.Abs("../..")
	if err != nil {
		panic(err)
	}
	if err := runScript("create-cluster.sh"); err != nil {
		_ = runScript("delete-cluster.sh")
		fmt.Fprintf(os.Stderr, "cluster setup failed: %v\n", err)
		os.Exit(1)
	}
	code := m.Run()
	_ = runScript("delete-cluster.sh")
	os.Exit(code)
}

func runScript(script string) error {
	cmd := exec.Command("bash", filepath.Join(repoRoot, "scripts", script), clusterName)
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "ADMIN_PORT=18080")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %v\n%s", script, err, out)
	}
	return nil
}

func kubectl(args ...string) (string, error) {
	cmd := exec.Command("kubectl", append([]string{"--context", kubeContext}, args...)...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func mustKubectl(t *testing.T, args ...string) string {
	t.Helper()
	out, err := kubectl(args...)
	if err != nil {
		t.Fatalf("kubectl %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func adminRequest(t *testing.T, method, path, body string) {
	t.Helper()
	req, err := http.NewRequest(method, adminBase+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("%s %s: status %d, want 204", method, path, resp.StatusCode)
	}
}

// waitFor polls cond every 2s until it returns true or the timeout expires.
func waitFor(t *testing.T, what string, timeout time.Duration, cond func() (bool, string)) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last string
	for time.Now().Before(deadline) {
		ok, out := cond()
		if ok {
			return
		}
		last = out
		time.Sleep(2 * time.Second)
	}
	t.Fatalf("timed out waiting for %s; last output:\n%s", what, last)
}

// topLine returns the whitespace-joined `kubectl top` line whose first
// column equals name, or "".
func topLine(kind, name string, extraArgs ...string) string {
	args := append([]string{"top", kind, "--no-headers"}, extraArgs...)
	out, err := kubectl(args...)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == name {
			return strings.Join(fields, " ")
		}
	}
	return ""
}

func TestMetricsFlow(t *testing.T) {
	mustKubectl(t, "apply", "-f", filepath.Join(repoRoot, "deploy", "node.yaml"))
	mustKubectl(t, "apply", "-f", filepath.Join(repoRoot, "deploy", "pod.yaml"))

	t.Run("SetSinglePod", func(t *testing.T) {
		adminRequest(t, "PUT", "/api/v1/pods/default/test-pod",
			`{"cpu":"123m","memory":"64Mi","nodeName":"node-1"}`)
		waitFor(t, "test-pod in kubectl top pod", 90*time.Second, func() (bool, string) {
			line := topLine("pod", "test-pod", "-n", "default")
			return strings.Contains(line, "123m") && strings.Contains(line, "64Mi"), line
		})
	})

	t.Run("NodeAggregation", func(t *testing.T) {
		adminRequest(t, "PUT", "/api/v1/pods/default/extra-pod",
			`{"cpu":"200m","memory":"32Mi","nodeName":"node-1"}`)
		// 123m + 200m = 323m, 64Mi + 32Mi = 96Mi
		waitFor(t, "aggregated node metrics", 60*time.Second, func() (bool, string) {
			line := topLine("node", "node-1")
			return strings.Contains(line, "323m") && strings.Contains(line, "96Mi"), line
		})
	})

	t.Run("BulkReplace", func(t *testing.T) {
		adminRequest(t, "PUT", "/api/v1/pods", `[
			{"namespace":"default","name":"bulk-a","cpu":"100m","memory":"16Mi","nodeName":"node-1"},
			{"namespace":"default","name":"bulk-b","cpu":"50m","memory":"16Mi","nodeName":"node-1"}]`)
		waitFor(t, "bulk-replaced pods in kubectl top", 60*time.Second, func() (bool, string) {
			out, err := kubectl("top", "pod", "-n", "default", "--no-headers")
			if err != nil {
				return false, out
			}
			ok := strings.Contains(out, "bulk-a") &&
				strings.Contains(out, "bulk-b") &&
				!strings.Contains(out, "test-pod")
			return ok, out
		})
	})

	t.Run("DeleteOne", func(t *testing.T) {
		adminRequest(t, "DELETE", "/api/v1/pods/default/bulk-a", "")
		waitFor(t, "bulk-a gone from kubectl top", 60*time.Second, func() (bool, string) {
			out, err := kubectl("top", "pod", "-n", "default", "--no-headers")
			if err != nil {
				return false, out
			}
			return strings.Contains(out, "bulk-b") && !strings.Contains(out, "bulk-a"), out
		})
	})
}
```

- [ ] **Step 2: Verify it compiles without running**

Run: `go vet -tags integration ./test/integration/`
Expected: no output (clean).

- [ ] **Step 3: Write `scripts/integration-test.sh`**

```bash
#!/usr/bin/env bash
# Runs the kwok integration test (creates and destroys cluster msm-itest).
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
go test -tags integration -count=1 -timeout 15m -v ./test/integration/
```

```bash
chmod +x scripts/integration-test.sh
```

- [ ] **Step 4: Run the integration test**

Run: `scripts/integration-test.sh`
Expected: `--- PASS: TestMetricsFlow` with all four subtests, `ok` at the end. Takes a few minutes (cluster creation dominates). On failure the cluster is still torn down by TestMain; if it leaks (e.g. SIGKILL), clean with `scripts/delete-cluster.sh msm-itest`.

- [ ] **Step 5: Commit**

```bash
git add test/ scripts/integration-test.sh
git commit -m "test: kwok end-to-end integration test via kubectl top"
```

---

### Task 9: Project docs

**Files:**
- Create: `CLAUDE.md`, `README.md`

- [ ] **Step 1: Write `CLAUDE.md`**

```markdown
# metrics-server-mock

Mock `metrics.k8s.io/v1beta1` server for KWOK clusters. Replaces
metrics-server entirely: no pod annotations, no scrape delay. An HTTP admin
API mutates an in-memory store; `kubectl top` reflects changes immediately.

## Commands

- Unit tests: `go test ./...`
- Build: `go build ./cmd/metrics-server-mock`
- Create cluster + deploy mock: `scripts/create-cluster.sh <name>` (default `mock`, admin port via `ADMIN_PORT`, default 18080)
- Tear down: `scripts/delete-cluster.sh <name>`
- Integration test (real kwok cluster, ~3-5 min): `scripts/integration-test.sh`

## Architecture

One binary, two listeners:
- HTTPS :8443 — `metrics.k8s.io/v1beta1` (discovery, pods, nodes). Registered
  in the cluster as an aggregated APIService (`insecureSkipTLSVerify: true`,
  self-signed in-memory cert).
- HTTP :8080 — admin API (`internal/adminapi`), no auth.

Wiring into kwok (see `scripts/create-cluster.sh`): selector-less Service +
manual Endpoints pointing at the mock container's IP on the `kwok-<cluster>`
docker network + APIService `v1beta1.metrics.k8s.io`.

Node metrics are NOT stored — derived by summing pod usage per `nodeName`
(`internal/store`). Pods without metrics set are absent from responses, like
real metrics-server before first scrape. Label/field selectors are ignored.

## Admin API

- `PUT /api/v1/pods/{ns}/{name}` — `{"cpu":"100m","memory":"64Mi","nodeName":"node-1","containers":[...]}`.
  `containers` optional (single container named after the pod synthesized);
  when present it wins over top-level cpu/memory.
- `PUT /api/v1/pods` — bulk replace all (array of the above + `namespace`/`name` fields)
- `DELETE /api/v1/pods/{ns}/{name}`, `DELETE /api/v1/pods` (clear), `GET /api/v1/pods` (dump)

## Gotchas

- The Endpoints IP is the container's docker-network IP, captured at deploy
  time; recreating the mock container requires re-running the kubectl apply
  part of create-cluster.sh (or the whole script — it is idempotent).
- Integration test uses fixed cluster name `msm-itest` and host port 18080;
  a leaked cluster (SIGKILL) is cleaned with `scripts/delete-cluster.sh msm-itest`.
- Fake pods must tolerate the `kwok.x-k8s.io/node` taint and set `nodeName`
  directly (no scheduler in the test flow) — see `deploy/pod.yaml`.
```

- [ ] **Step 2: Write `README.md`**

Short version of the same: what it is, why (KWOK metrics-server is annotation-driven and delayed), quickstart (`scripts/create-cluster.sh`, curl example, `kubectl top pod`), admin API table, teardown. Reuse the wording from CLAUDE.md; keep it under 80 lines.

- [ ] **Step 3: Commit**

```bash
git add CLAUDE.md README.md
git commit -m "docs: project CLAUDE.md and README"
```

---

## Self-Review (done at write time)

- **Spec coverage:** store (T1), TLS (T2), metrics API incl. discovery/404s/health (T3), admin API incl. atomic bulk validation (T4), main (T5), Dockerfile (T6), Service/Endpoints/APIService wiring + scripts (T7), integration test with exact-value assertions, bulk replace, node aggregation, delete (T8), docs (T9). Out-of-scope items (selectors, auth, watching kube API) are constraints, not tasks. ✔
- **Placeholders:** README step describes content by reference to CLAUDE.md written in full one step earlier — acceptable. Everything else is complete code. ✔
- **Type consistency:** `store.PodMetrics`/`ContainerMetrics`/`NodeMetrics` field names match across T1/T3/T4; `New(st).Handler()` used identically in T3/T4/T5; admin `PodSpec` JSON matches integration test payloads and CLAUDE.md examples. `topLine` defined once (step 2 replaces step 1 draft). ✔
