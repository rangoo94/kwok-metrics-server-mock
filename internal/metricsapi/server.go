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
