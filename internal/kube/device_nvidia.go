package kube

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"farshmac/internal/metrics"
	"farshmac/internal/podtoast"
)

// nvidia-smi is injected into many GPU workloads by the NVIDIA container
// runtime. Execute it in the workload's normal security context, never from
// the elevated PodToast server. This reports the device visible to the
// workload; other clients sharing it can contribute to its utilization.
func readContainerNVIDIA(ctx context.Context, executor Executor, ref ContainerRef, id string) ([]deviceSample, error) {
	var out, stderr bytes.Buffer
	const maxOutput = 16 << 10
	command := []string{"/usr/bin/nvidia-smi", "--query-gpu=uuid,pci.bus_id,utilization.gpu,memory.used", "--format=csv,noheader,nounits"}
	err := executor.Stream(ctx, ref, ExecOptions{Command: command,
		Stdout: &limitedWriter{w: &out, limit: maxOutput + 1}, Stderr: &limitedWriter{w: &stderr, limit: 1024}})
	if err != nil {
		if shellMissing(err, stderr.String()+" "+err.Error()) {
			return nil, fmt.Errorf("%s has no nvidia-smi; enable the NVIDIA driver utility or use the PodToast node collector", ref.Container)
		}
		return nil, fmt.Errorf("%s nvidia-smi: %w", ref.Container, err)
	}
	if out.Len() > maxOutput {
		return nil, fmt.Errorf("%s nvidia-smi output exceeds limit", ref.Container)
	}
	samples := parseContainerNVIDIA(out.Bytes(), id)
	if len(samples) == 0 {
		return nil, fmt.Errorf("%s nvidia-smi reported no supported GPU metrics", ref.Container)
	}
	return samples, nil
}

func parseContainerNVIDIA(body []byte, id string) []deviceSample {
	reader := csv.NewReader(bytes.NewReader(body))
	reader.FieldsPerRecord = 4
	var samples []deviceSample
	seen := map[string]bool{}
	for len(samples) < 64 {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			continue
		}
		device := strings.TrimSpace(row[0])
		if !strings.HasPrefix(device, "GPU-") || len(device) > 80 || seen[device] {
			continue
		}
		seen[device] = true
		if pci := podtoast.CanonicalPCIAddress(row[1]); strings.Count(pci, ":") == 2 && len(pci) <= 16 {
			device = pci
		}
		if pct, err := strconv.ParseUint(strings.TrimSpace(row[2]), 10, 8); err == nil && pct <= 100 {
			samples = append(samples, deviceSample{
				Sample: metrics.Sample{Name: podtoast.DeviceUtilizationMetric, Value: float64(pct) / 100,
					Labels: map[string]string{"device": device, "runtime_id": id}},
				driver: "nvidia", engine: "GPU (device)",
			})
		}
		if mib, err := strconv.ParseUint(strings.TrimSpace(row[3]), 10, 44); err == nil {
			samples = append(samples, deviceSample{
				Sample: metrics.Sample{Name: podtoast.DeviceMemoryMetric, Value: float64(mib << 20),
					Labels: map[string]string{"device": device, "runtime_id": id, "memory_scope": "device"}},
				driver: "nvidia", engine: "memory",
			})
		}
	}
	return samples
}
