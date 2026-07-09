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
