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
	if specs == nil {
		writeError(w, http.StatusBadRequest, "body must be a JSON array of pods")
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
