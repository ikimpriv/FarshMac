package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"farshmac/internal/metrics"
	"farshmac/internal/podtoast"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

type nvidiaFixtureExecutor struct{ t *testing.T }

func (x nvidiaFixtureExecutor) Stream(_ context.Context, ref ContainerRef, opts ExecOptions) error {
	x.t.Helper()
	want := []string{"/usr/bin/nvidia-smi", "--query-gpu=uuid,pci.bus_id,utilization.gpu,memory.used", "--format=csv,noheader,nounits"}
	if ref.Container != "worker" || !reflect.DeepEqual(opts.Command, want) || opts.TTY || opts.Stdin != nil {
		x.t.Fatalf("unexpected NVIDIA query: %v %v", ref, opts.Command)
	}
	_, err := fmt.Fprint(opts.Stdout, "GPU-idle, [N/A], 0, 0\nGPU-active, [N/A], 74, 512\nGPU-unknown, [N/A], [N/A], [N/A]\nGPU-active, [N/A], 10, 7\n")
	return err
}

func TestNVIDIAFallbackKeepsIdleGPUAndDeviceScope(t *testing.T) {
	ref := ContainerRef{Namespace: "demo", Pod: "app", Container: "worker"}
	samples, err := readContainerNVIDIA(context.Background(), nvidiaFixtureExecutor{t}, ref, "current")
	if err != nil {
		t.Fatal(err)
	}
	body := string(devicePrometheus(samples, map[string]string{"current": "worker"}))
	for _, want := range []string{`device="GPU-idle",engine="GPU (device)",container="worker"} 0`, `device="GPU-active",engine="GPU (device)",container="worker"} 0.74`} {
		if !strings.Contains(body, want) {
			t.Fatal(body)
		}
	}
	if strings.Contains(body, "GPU-unknown") || len(samples) != 4 {
		t.Fatal(body)
	}
	parsed, err := metrics.Parse([]byte(body))
	if err != nil || len(parsed) != 4 {
		t.Fatalf("invalid Prometheus metrics: %v (%v)", parsed, err)
	}
	for _, sample := range parsed {
		if sample.Name == podtoast.DeviceMemoryMetric && sample.Labels["device"] == "GPU-active" &&
			(sample.Value != 512<<20 || sample.Labels["memory_scope"] != "device") {
			t.Fatal(sample)
		}
	}
}

func TestDeviceMetricsNodeAndPodIsolation(t *testing.T) {
	makeSample := func(name string, value float64, labels map[string]string) metrics.Sample {
		return metrics.Sample{Name: name, Value: value, Labels: labels}
	}
	var samples []deviceSample
	for _, s := range []struct {
		source string
		sample metrics.Sample
	}{
		{blaizeDevicePlugin, makeSample("gsp_core_util_percent", 80, map[string]string{"device": "accel0", "node": "node"})},
		{blaizeDevicePlugin, makeSample("gsp_core_util_percent", 99, map[string]string{"device": "accel1", "node": "other"})},
		{podToastDeviceCollector, makeSample(podtoast.DeviceUtilizationMetric, .75, map[string]string{"device": "accel0", "driver": "blaize", "engine": "core"})},
		{podToastDeviceCollector, makeSample(podtoast.DeviceUtilizationMetric, .8, map[string]string{"device": "GPU-test", "driver": "nvidia", "engine": "gpu"})},
		{podToastDeviceCollector, makeSample(podtoast.DeviceUtilizationMetric, .4, map[string]string{"device": "GPU-test", "driver": "nvidia", "engine": "sm", "runtime_id": "wanted"})},
		{podToastDeviceCollector, makeSample(podtoast.DeviceUtilizationMetric, .3, map[string]string{"device": "GPU-test", "driver": "nvidia", "engine": "sm", "runtime_id": "other"})},
	} {
		if v, ok := normalizeDeviceSample(s.source, "node", s.sample); ok {
			samples = append(samples, v)
		}
	}
	node, err := metrics.Parse(devicePrometheus(samples, nil))
	if err != nil || len(node) != 2 {
		t.Fatalf("node: %v, %v", node, err)
	}
	for _, sample := range node {
		if sample.Value != .8 || sample.Labels["runtime_id"] != "" {
			t.Fatal(sample)
		}
	}
	pod, err := metrics.Parse(devicePrometheus(samples, map[string]string{"wanted": "app"}))
	if err != nil || len(pod) != 1 || pod[0].Value != .4 || pod[0].Labels["container"] != "app" || pod[0].Labels["runtime_id"] != "" {
		t.Fatalf("pod: %v, %v", pod, err)
	}
}

func TestDeviceMetricsUsesCollectorOnSelectedNode(t *testing.T) {
	id := strings.Repeat("a", 64)
	collector := func(name, node string) corev1.Pod {
		return corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ops", Labels: map[string]string{deviceCollectorLabel: podToastDeviceCollector}},
			Spec:       corev1.PodSpec{NodeName: node, Containers: []corev1.Container{{Ports: []corev1.ContainerPort{{Name: "metrics", ContainerPort: 9108}}}}},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version":
			fmt.Fprint(w, `{"gitVersion":"v1.32.0"}`)
		case "/api/v1/pods":
			if r.URL.Query().Get("fieldSelector") != "spec.nodeName=worker" {
				http.Error(w, "missing node selector", 400)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.PodList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "PodList"}, Items: []corev1.Pod{collector("a-wrong", "other"), collector("b-selected", "worker")}})
		case "/api/v1/namespaces/demo/pods/app":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.Pod{
				TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
				ObjectMeta: metav1.ObjectMeta{UID: "original"},
				Spec:       corev1.PodSpec{NodeName: "worker"},
				Status:     corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "app", ContainerID: "containerd://" + id, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}},
			})
		case "/api/v1/namespaces/ops/pods/http:b-selected:9108/proxy/metrics":
			fmt.Fprintf(w, "# TYPE %[1]s gauge\n%[1]s{device=\"GPU-a\",engine=\"gpu\",driver=\"nvidia\"} 0.8\n%[1]s{device=\"GPU-a\",engine=\"sm\",driver=\"nvidia\",runtime_id=%[2]q} 0.6\n", podtoast.DeviceUtilizationMetric, id)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	ctx := context.Background()
	client, err := NewFromConfig(ctx, &rest.Config{Host: server.URL}, Profile{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	reader := NewDeviceMetricsReader(client)
	node, err := reader.Node(ctx, "worker")
	if err != nil || !strings.Contains(string(node), " 0.8\n") || strings.Contains(string(node), " 0.6\n") {
		t.Fatalf("node: %s %v", node, err)
	}
	pod, err := reader.Pod(ctx, ContainerRef{Namespace: "demo", Pod: "app"}, "original")
	if err != nil || !strings.Contains(string(pod), `container="app"} 0.6`) || strings.Contains(string(pod), " 0.8\n") {
		t.Fatalf("pod: %s %v", pod, err)
	}
	if _, err = reader.Pod(ctx, ContainerRef{Namespace: "demo", Pod: "app"}, "older"); err == nil {
		t.Fatal("replaced pod accepted")
	}
}
