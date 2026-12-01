package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"farshmac/internal/metrics"
	"farshmac/internal/podtoast"
)

func TestDetachedMetricsSurvivesParentClose(t *testing.T) {
	a, err := New(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	s := metrics.NewSession("test pod", []metrics.Target{{ID: "metrics", Name: "metrics", Fetch: func(context.Context) ([]byte, error) { return []byte("# TYPE cpu counter\ncpu 1\n"), nil }}}, nil, func() { close(stopped) })
	a.Metrics = s
	g := NewWindowGroup(a)
	g.StartShell = false
	a.handleMetrics(Message{Type: "metrics", Key: "detach"})
	id, err := g.NewWindow(1)
	if err != nil {
		t.Fatal(err)
	}
	if a.Metrics != nil || g.Apps[id].Metrics != s || !g.Apps[id].MetricsOnly || g.Apps[id].Term != nil {
		t.Fatal("session was not transferred")
	}
	if len(g.sessionSnapshot().Windows) != 1 {
		t.Fatal("metrics window must not become a saved file panel")
	}
	g.CloseWindow(1)
	select {
	case <-stopped:
		t.Fatal("parent closed metrics collector")
	default:
	}
	u := g.Poll(id)
	if u.Mode != "metrics" || u.Metrics == nil || !u.Metrics.Detached {
		t.Fatal(u.Mode, u.Metrics)
	}
	g.CloseWindow(id)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("closing metrics window leaked collector")
	}
}

func TestMetricsSelectionUsesMarkedPods(t *testing.T) {
	a, api := kubeApp(t)
	podWithContainers(api, "first", "app")
	podWithContainers(api, "second", "app")
	p := &a.Panels[0]
	p.Kube.invalidate("")
	a.error(p.Load("/shop/pods"))
	waitNetwork(t, a)
	p.Marked = map[string]bool{"first": true, "second": true}
	selectEntry(t, p, "..")
	refs := metricSelection(p)
	if len(refs) != 2 || refs[0].Container != "" || refs[1].Container != "" {
		t.Fatal(refs)
	}
	a.panelContextMenu()
	if a.Form == nil || a.Form.Choice[0] != "Live metrics…" {
		t.Fatal("marked pods should work even with cursor on parent")
	}
}
func TestCompactMetricsControlsAndCancellation(t *testing.T) {
	a, err := New(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	stopped := make(chan struct{})
	const devices = "# TYPE " + podtoast.DeviceUtilizationMetric + " gauge\n" +
		podtoast.DeviceUtilizationMetric + "{engine=\"core\"} 0.3\n" +
		podtoast.DeviceUtilizationMetric + "{engine=\"dma\"} 0.5\n" +
		podtoast.DeviceUtilizationMetric + "{engine=\"pcidma\"} 0.7\n" +
		"# TYPE " + podtoast.DeviceMemoryMetric + " gauge\n" +
		podtoast.DeviceMemoryMetric + "{driver=\"blaize\",device=\"accel0\",memory_scope=\"clients\"} 536870912\n"
	session := metrics.NewQuickSession("pod/app", []metrics.Target{{ID: "one", Fetch: func(context.Context) ([]byte, error) {
		return []byte(devices), nil
	}}}, nil, func() { close(stopped) })
	a.startCompactMetrics(session, "pod/app")
	if a.Foreign != nil || a.TermVisible || a.Panels[1].View != "Quick view" || a.Active != 0 {
		t.Fatal("compact metrics must occupy the neighboring panel")
	}
	deadline := time.Now().Add(time.Second)
	for !a.compactMetrics.hasDMA && time.Now().Before(deadline) {
		a.pollCompactMetrics()
		time.Sleep(time.Millisecond)
	}
	text := a.Draw().ANSI()
	if !strings.Contains(text, "Quick Live Metrics") {
		t.Fatal("compact panel not drawn")
	}
	a.Active = 1
	deviceChart := func() string {
		return quickMetricsSVG(a.compactMetrics, "Classic", 800, 720)
	}
	if svg := deviceChart(); !strings.Contains(svg, "one  30%") || strings.Contains(svg, "· dma") || strings.Contains(svg, "· pcidma") {
		t.Fatal("DMA charts should start hidden", svg)
	}
	a.compactMetricsKey(Message{Key: "d"})
	if svg := deviceChart(); !strings.Contains(svg, "one  50%") || !strings.Contains(svg, "one  70%") {
		t.Fatal("D did not reveal previously collected DMA samples", svg)
	}
	a.compactMetricsKey(Message{Key: "d"})
	if svg := deviceChart(); strings.Contains(svg, "· dma") || strings.Contains(svg, "· pcidma") {
		t.Fatal("D did not hide DMA charts again", svg)
	}
	if svg := deviceChart(); strings.Contains(svg, "Device memory") {
		t.Fatal("accelerator memory should start hidden", svg)
	}
	a.compactMetricsKey(Message{Key: "v"})
	if svg := deviceChart(); !strings.Contains(svg, "Device memory") || !strings.Contains(svg, "one  512.0M") {
		t.Fatal("V did not show accelerator memory in bytes", svg)
	}
	a.compactMetricsKey(Message{Key: "1"})
	if a.compactMetrics.enabled[0] {
		t.Fatal("CPU toggle failed")
	}
	a.compactMetricsKey(Message{Key: "Escape"})
	if a.compactMetrics != nil || a.Panels[1].View == "Quick view" {
		t.Fatal("previous file panel not restored")
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("compact collector leaked")
	}
}
