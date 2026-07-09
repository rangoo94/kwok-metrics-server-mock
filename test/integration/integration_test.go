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
