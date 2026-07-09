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
