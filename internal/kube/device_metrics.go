package kube

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"farshmac/internal/metrics"
	"farshmac/internal/podtoast"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const deviceCollectorLabel = "app.kubernetes.io/name"
const podToastDeviceCollector = "podtoast-device-metrics"
const blaizeDevicePlugin = "blaize-device-plugin"

type deviceSample struct {
	metrics.Sample
	engine, driver string
}

type deviceNodeCache struct {
	sync.Mutex
	at      time.Time
	samples []deviceSample
	err     error
}

type DeviceMetricsReader struct {
	client *Client
	mu     sync.Mutex
	nodes  map[string]*deviceNodeCache
}

func NewDeviceMetricsReader(c *Client) *DeviceMetricsReader {
	return &DeviceMetricsReader{client: c, nodes: map[string]*deviceNodeCache{}}
}

func (r *DeviceMetricsReader) read(ctx context.Context, node string) ([]deviceSample, error) {
	r.mu.Lock()
	cache := r.nodes[node]
	if cache == nil {
		cache = &deviceNodeCache{}
		r.nodes[node] = cache
	}
	r.mu.Unlock()
	cache.Lock()
	defer cache.Unlock()
	if time.Since(cache.at) < 2*time.Second {
		return cache.samples, cache.err
	}
	cache.samples, cache.err = r.fetchNode(ctx, node)
	if ctx.Err() == nil {
		cache.at = time.Now()
	}
	return cache.samples, cache.err
}

func (r *DeviceMetricsReader) fetchNode(ctx context.Context, node string) ([]deviceSample, error) {
	pods, err := r.client.core.CoreV1().Pods("").List(ctx, metav1.ListOptions{
		FieldSelector: "spec.nodeName=" + node,
		LabelSelector: deviceCollectorLabel + " in (" + podToastDeviceCollector + "," + blaizeDevicePlugin + ")",
		Limit:         32,
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(pods.Items, func(i, j int) bool {
		a, b := pods.Items[i], pods.Items[j]
		return a.Namespace+"/"+a.Name < b.Namespace+"/"+b.Name
	})
	var result []deviceSample
	used := map[string]bool{}
	for _, pod := range pods.Items {
		kind := pod.Labels[deviceCollectorLabel]
		if pod.Spec.NodeName != node || pod.Status.Phase != corev1.PodRunning || used[kind] {
			continue
		}
		if kind != podToastDeviceCollector && kind != blaizeDevicePlugin {
			continue
		}
		port := endpointPort(&pod, "metrics")
		if port < 1 || port > 65535 {
			continue
		}
		name := fmt.Sprintf("http:%s:%d", pod.Name, port)
		stream, err := r.client.raw.Get().AbsPath("/api/v1/namespaces/" + url.PathEscape(pod.Namespace) + "/pods/" + url.PathEscape(name) + "/proxy/metrics").Stream(ctx)
		if err != nil {
			continue
		}
		body, err := io.ReadAll(io.LimitReader(stream, metrics.MaxBody+1))
		stream.Close()
		if err != nil {
			continue
		}
		samples, err := metrics.Parse(body)
		if err != nil {
			continue
		}
		used[kind] = true
		for _, sample := range samples {
			if d, ok := normalizeDeviceSample(kind, node, sample); ok {
				result = append(result, d)
			}
		}
	}
	return result, ctx.Err()
}

func normalizeDeviceSample(source, node string, sample metrics.Sample) (deviceSample, bool) {
	d := deviceSample{Sample: sample}
	if device := sample.Labels["device"]; device == "" || len(device) > 96 {
		return d, false
	}
	switch source {
	case podToastDeviceCollector:
		d.engine, d.driver = sample.Labels["engine"], sample.Labels["driver"]
		if sample.Name != podtoast.DeviceUtilizationMetric && sample.Name != podtoast.DeviceMemoryMetric ||
			d.engine == "" || len(d.engine) > 48 || d.driver == "" || len(d.driver) > 48 {
			return d, false
		}
	case blaizeDevicePlugin:
		if sample.Labels["node"] != node {
			return d, false
		}
		d.driver = "blaize"
		switch sample.Name {
		case "gsp_core_util_percent":
			d.engine = "core"
		case "gsp_dma_util_percent":
			d.engine = "dma"
		case "gsp_pciedma_util_percent":
			d.engine = "pcidma"
		case "gsp_process_memory_bytes":
			d.engine = "memory"
		default:
			return d, false
		}
		if d.engine != "memory" {
			d.Value /= 100
		}
	}
	if math.IsInf(d.Value, 0) || d.Value < 0 {
		return d, false
	}
	if d.engine != "memory" {
		d.Value = min(d.Value, 1)
	} else if math.IsNaN(d.Value) {
		return d, false
	}
	return d, true
}

type deviceScope struct{ id, container string }

func devicePrometheus(samples []deviceSample, containers map[string]string) []byte {
	var body bytes.Buffer
	declared := map[string]bool{}
	exported := map[string]bool{}
	blaizeMemory := map[string]float64{}
	memoryClients := map[string]float64{}
	fdMemory := map[string]bool{}
	for _, s := range samples {
		if s.driver != "blaize" {
			continue
		}
		if s.Name == "gsp_process_memory_bytes" {
			if id := s.Labels["client_id"]; id != "" {
				key := s.Labels["device"] + "/" + id
				memoryClients[key] = max(memoryClients[key], s.Value)
			}
		} else if s.Name == podtoast.DeviceMemoryMetric {
			fdMemory[s.Labels["device"]] = true
		} else if s.Name != podtoast.DeviceUtilizationMetric {
			exported[s.Labels["device"]+"/"+s.engine] = true
		}
	}
	if containers == nil && len(memoryClients) > 0 {
		for key, size := range memoryClients {
			device := key[:strings.LastIndexByte(key, '/')]
			if !fdMemory[device] {
				blaizeMemory[device] += size
			}
		}
		devices := make([]string, 0, len(blaizeMemory))
		for device := range blaizeMemory {
			devices = append(devices, device)
		}
		sort.Strings(devices)
		samples = append([]deviceSample(nil), samples...)
		for _, device := range devices {
			samples = append(samples, deviceSample{Sample: metrics.Sample{Name: podtoast.DeviceMemoryMetric,
				Value: blaizeMemory[device], Labels: map[string]string{"device": device, "memory_scope": "clients"}},
				driver: "blaize", engine: "memory"})
		}
	}
	seen := map[deviceScope]bool{}
	for _, s := range samples {
		if s.Name == "gsp_process_memory_bytes" {
			continue
		}
		id := s.Labels["runtime_id"]
		container := containers[id]
		if containers == nil && id != "" || containers != nil && container == "" {
			continue
		}
		// Prefer the explicit GSP inventory including idle devices over a
		// second fdinfo reading of the same node hardware.
		if s.driver == "blaize" && s.Name == podtoast.DeviceUtilizationMetric && exported[s.Labels["device"]+"/"+s.engine] {
			continue
		}
		key := deviceScope{s.driver + "/" + s.Labels["device"] + "/" + s.engine, container}
		if seen[key] {
			continue
		}
		seen[key] = true
		// Kernel/exporter labels are untrusted. Prometheus quoted labels
		// allow only escaped quote, backslash and newline.
		quote := func(s string) string {
			return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
		}
		name := podtoast.DeviceUtilizationMetric
		labels := fmt.Sprintf("driver=%s,device=%s,engine=%s,container=%s", quote(s.driver), quote(s.Labels["device"]), quote(s.engine), quote(container))
		if s.Name == podtoast.DeviceMemoryMetric {
			name = podtoast.DeviceMemoryMetric
			labels += ",memory_scope=" + quote(s.Labels["memory_scope"])
		}
		if !declared[name] {
			fmt.Fprintf(&body, "# TYPE %s gauge\n", name)
			declared[name] = true
		}
		fmt.Fprintf(&body, "%s{%s} %g\n", name, labels, s.Value)
		if len(seen) >= 128 {
			break
		}
	}
	return body.Bytes()
}

func (r *DeviceMetricsReader) Node(ctx context.Context, node string) ([]byte, error) {
	samples, err := r.read(ctx, node)
	if err != nil {
		return nil, err
	}
	return devicePrometheus(samples, nil), nil
}

func (r *DeviceMetricsReader) Pod(ctx context.Context, ref ContainerRef, uid string, selected ...string) ([]byte, error) {
	pod, err := r.client.Pod(ctx, ref.Namespace, ref.Pod)
	if err != nil {
		return nil, err
	}
	if string(pod.UID) != uid {
		return nil, fmt.Errorf("pod was replaced; reopen metrics")
	}
	containers := map[string]string{}
	allowed := map[string]bool{}
	for _, name := range selected {
		allowed[name] = true
	}
	for _, st := range append(pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses...) {
		_, id, ok := strings.Cut(st.ContainerID, "://")
		if ok && len(id) == 64 && st.State.Running != nil &&
			(ref.Container == "" || ref.Container == st.Name) && (len(allowed) == 0 || allowed[st.Name]) {
			containers[id] = st.Name
		}
	}
	if pod.Spec.NodeName == "" || len(containers) == 0 {
		return nil, fmt.Errorf("NVIDIA: no selected containers are running")
	}
	discovery, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	samples, nodeErr := r.read(discovery, pod.Spec.NodeName)
	cancel()
	samples = append([]deviceSample(nil), samples...)
	covered := map[string]bool{}
	for _, sample := range samples {
		if sample.Name == podtoast.DeviceUtilizationMetric && sample.driver == "nvidia" && !math.IsNaN(sample.Value) {
			covered[sample.Labels["runtime_id"]] = true
		}
	}
	var fallbackErr error
	for _, ctr := range append(pod.Spec.Containers, pod.Spec.InitContainers...) {
		if !containerHasNVIDIAResources(ctr) || ctx.Err() != nil {
			continue
		}
		for id, name := range containers {
			if name != ctr.Name {
				continue
			}
			target := ref
			target.Container = ctr.Name
			got, err := readContainerNVIDIA(ctx, r.client.Executor(), target, id)
			if err != nil {
				fallbackErr = err
				continue
			}
			for _, sample := range got {
				if sample.Name == podtoast.DeviceMemoryMetric || !covered[id] {
					samples = append(samples, sample)
				}
			}
		}
	}
	body := devicePrometheus(samples, containers)
	if len(body) == 0 {
		if fallbackErr != nil {
			return nil, fmt.Errorf("NVIDIA in %s: %w", ref.Pod, fallbackErr)
		}
		if nodeErr != nil {
			return nil, fmt.Errorf("NVIDIA exporter on %s: %w", pod.Spec.NodeName, nodeErr)
		}
		return nil, fmt.Errorf("NVIDIA: no device samples for the selected containers")
	}
	return body, nil
}

func hasNVIDIAResources(pod *corev1.Pod) bool {
	for _, container := range append(pod.Spec.Containers, pod.Spec.InitContainers...) {
		if containerHasNVIDIAResources(container) {
			return true
		}
	}
	return false
}

func containerHasNVIDIAResources(container corev1.Container) bool {
	for _, list := range []corev1.ResourceList{container.Resources.Requests, container.Resources.Limits} {
		for name, quantity := range list {
			if strings.HasPrefix(string(name), "nvidia.com/") && quantity.Sign() > 0 {
				return true
			}
		}
	}
	return false
}
