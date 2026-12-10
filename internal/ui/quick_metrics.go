package ui

import (
	"sort"
	"strings"

	"farshmac/internal/docker"
	"farshmac/internal/kube"
	"farshmac/internal/metrics"
	"farshmac/internal/podtoast"
)

// Discover each pod once even when multiple containers of it are selected.
// A whole-pod selection subsumes its individual container selections.
func quickMetricRefs(refs []kube.ContainerRef) ([]kube.ContainerRef, map[string][]string) {
	var out []kube.ContainerRef
	filters := map[string][]string{}
	seen := map[string]bool{}
	whole := map[string]bool{}
	for _, ref := range refs {
		key := ref.Namespace + "/" + ref.Pod
		if !seen[key] {
			seen[key] = true
			r := ref
			r.Container = ""
			out = append(out, r)
		}
		if ref.Container == "" {
			whole[key] = true
		} else {
			filters[key] = append(filters[key], ref.Container)
		}
	}
	for key := range whole {
		delete(filters, key)
	}
	return out, filters
}
func dockerMetricSelection(p *Panel) []docker.Container {
	if p.Docker == nil || strings.HasPrefix(p.Path, "/Volumes") {
		return nil
	}
	var out []docker.Container
	seen := map[string]bool{}
	add := func(name string) {
		if c, _, _, ok := p.Docker.location(name); ok && c.State == "running" && !seen[c.ID] {
			seen[c.ID] = true
			out = append(out, c)
		}
	}
	if _, _, _, ok := p.Docker.location(p.Path); ok {
		add(p.Path)
	} else {
		for _, name := range p.Selected() {
			add(name)
		}
	}
	return out
}
func (a *App) toggleQuickMetrics() {
	p := &a.Panels[a.Active]
	if !p.actionContext().allows(panelFileViewAction) {
		return
	}
	if a.compactMetrics != nil {
		a.stopCompactMetrics(true)
		return
	}
	if p.Kube != nil {
		refs := metricSelection(p)
		if len(refs) == 0 {
			a.openQuickMetricsGroup(p)
			return
		}
		if len(refs) > 32 {
			a.Status = "Select at most 32 pods/containers"
			return
		}
		a.openMetrics(metricsLaunch{Config: p.Kube.client.Config(), Profile: p.Kube.profile, Ref: refs[0], Refs: refs, Text: true})
		return
	}
	if p.Docker != nil {
		containers := dockerMetricSelection(p)
		if len(containers) > 0 {
			if len(containers) > 32 {
				a.Status = "Select at most 32 containers"
				return
			}
			a.dockerMetrics(p.Docker, containers, true)
			return
		}
	}
	a.Status = "Quick Live Metrics: select Kubernetes pods/containers or running Docker containers"
}
func metricScope(d metrics.Descriptor) string {
	labels := d.Labels
	parts := []string{}
	for _, key := range []string{"farshmac_namespace", "farshmac_pod", "farshmac_container"} {
		if labels[key] != "" {
			parts = append(parts, labels[key])
		}
	}
	if len(parts) == 0 {
		return d.Target
	}
	return strings.Join(parts, "/")
}
func quickSeriesIDs(catalog []metrics.Descriptor) []string {
	return quickSeriesIDsForView(catalog, 0, false, false)
}

func quickSeriesIDsForView(catalog []metrics.Descriptor, memoryMode int, showDMA, showDeviceMemory bool) []string {
	chosen := map[string]metrics.Descriptor{}
	priority := map[string]int{}
	var devices, optional []string
	type deviceKey struct{ scope, driver, device, name string }
	key := func(d metrics.Descriptor) deviceKey {
		return deviceKey{metricScope(d), d.Labels["driver"], d.Labels["device"], d.Name}
	}
	scoped := map[deviceKey]bool{}
	for _, d := range catalog {
		if d.Name == podtoast.DeviceUtilizationMetric && d.Labels["engine"] != "GPU (device)" ||
			d.Name == podtoast.DeviceMemoryMetric && d.Labels["memory_scope"] == "clients" {
			scoped[key(d)] = true
		}
	}
	for _, d := range catalog {
		if d.Name == podtoast.DeviceMemoryMetric {
			if showDeviceMemory && !(d.Labels["memory_scope"] == "device" && scoped[key(d)]) {
				optional = append(optional, d.ID)
			}
			continue
		}
		if d.Name == podtoast.DeviceUtilizationMetric {
			if d.Labels["engine"] == "GPU (device)" && scoped[key(d)] {
				continue
			}
			if isDMAMetric(d) {
				if showDMA {
					optional = append(optional, d.ID)
				}
			} else {
				devices = append(devices, d.ID)
			}
			continue
		}
		group := basicMetric(d.Name)
		if group < 0 || group == 1 && !quickMemoryMatches(d.Name, memoryMode) {
			continue
		}
		key := string(rune('0'+group)) + "/" + metricScope(d)
		p := 1
		if strings.HasPrefix(d.Name, "podtoast_") {
			p = 3
		} else if strings.HasPrefix(d.Name, "container_") {
			p = 2
		}
		if old, ok := chosen[key]; !ok || p > priority[key] || p == priority[key] && d.ID < old.ID {
			chosen[key] = d
			priority[key] = p
		}
	}
	keys := make([]string, 0, len(chosen))
	for key := range chosen {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	ids := make([]string, 0, len(keys))
	for _, key := range keys {
		ids = append(ids, chosen[key].ID)
	}
	sort.Strings(devices)
	sort.Strings(optional)
	devices = append(devices, optional...)
	// Leave room for device history even when many workload charts are open.
	reserved := min(len(devices), max(12, metrics.MaxSelected-len(ids)))
	return append(ids[:min(len(ids), metrics.MaxSelected-reserved)], devices[:reserved]...)
}

func quickMemoryMatches(name string, mode int) bool {
	switch mode {
	case 0:
		return name == "podtoast_memory_working_set_bytes" || name == "container_memory_working_set_bytes" || name == "kubernetes_container_memory_usage_bytes"
	case 1:
		return name == "podtoast_memory_anonymous_bytes"
	case 2:
		return name == "podtoast_memory_file_cache_bytes" || name == "container_memory_cache"
	case 3:
		return name == "podtoast_memory_usage_bytes" || name == "container_memory_usage_bytes"
	}
	return false
}
