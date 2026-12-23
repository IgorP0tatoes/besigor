package metrics

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// nvidiaQuery allows unit tests to stub nvidia-smi output.
var nvidiaQuery = runNvidiaSMI

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func f64ptr(v float64) *float64 {
	return &v
}

func validTempC(c float64) bool {
	return !math.IsNaN(c) && !math.IsInf(c, 0) && c > 0 && c < 150
}

// readMilliTemp reads a Linux sysfs temperature file (millidegrees C).
func readMilliTemp(path string) (float64, bool) {
	raw := readTrim(path)
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, false
	}
	c := v / 1000.0
	if !validTempC(c) {
		return 0, false
	}
	return c, true
}

// readCPUTemp returns the main CPU package/die temperature in °C, or nil if
// no CPU thermal sensor is exposed (e.g. inside most VMs).
func readCPUTemp(p Paths) *float64 {
	if c, ok := readCPUHwmon(p); ok {
		return f64ptr(round1(c))
	}
	if c, ok := readCPUThermalZone(p); ok {
		return f64ptr(round1(c))
	}
	return nil
}

// cpuHwmonPriority ranks hwmon driver names: higher wins.
func cpuHwmonPriority(name string) int {
	switch strings.ToLower(name) {
	case "coretemp", "k10temp", "zenpower", "fam15h_power":
		return 3
	case "cpu_thermal", "cpu-thermal", "soc_thermal", "soc-thermal", "bcm2835_thermal", "x86_pkg_temp", "armada_thermal", "rk_thermal":
		return 2
	case "acpitz":
		return 1
	default:
		return 0
	}
}

func readCPUHwmon(p Paths) (float64, bool) {
	dirs, err := filepath.Glob(p.sys("class", "hwmon", "hwmon*"))
	if err != nil || len(dirs) == 0 {
		return 0, false
	}
	sort.Strings(dirs)

	bestPrio := 0
	bestTemp := 0.0
	hasBest := false

	for _, dir := range dirs {
		name := strings.ToLower(readTrim(filepath.Join(dir, "name")))
		prio := cpuHwmonPriority(name)
		if prio == 0 || prio < bestPrio {
			continue
		}
		temp, ok := pickCPUHwmonTemp(dir, name)
		if !ok {
			continue
		}
		if prio > bestPrio || !hasBest || temp > bestTemp {
			bestPrio = prio
			bestTemp = temp
			hasBest = true
		}
	}
	return bestTemp, hasBest
}

func pickCPUHwmonTemp(dir, driver string) (float64, bool) {
	inputs, err := filepath.Glob(filepath.Join(dir, "temp*_input"))
	if err != nil || len(inputs) == 0 {
		return 0, false
	}
	sort.Strings(inputs)

	var preferred, fallback []float64
	for _, in := range inputs {
		c, ok := readMilliTemp(in)
		if !ok {
			continue
		}
		labelPath := strings.TrimSuffix(in, "_input") + "_label"
		label := strings.ToLower(readTrim(labelPath))
		switch driver {
		case "coretemp":
			if strings.Contains(label, "package") {
				preferred = append(preferred, c)
			} else {
				fallback = append(fallback, c)
			}
		case "k10temp", "zenpower":
			if label == "tctl" || label == "tdie" {
				preferred = append(preferred, c)
			} else {
				fallback = append(fallback, c)
			}
		default:
			fallback = append(fallback, c)
		}
	}

	pick := preferred
	if len(pick) == 0 {
		pick = fallback
	}
	if len(pick) == 0 {
		return 0, false
	}
	maxV := pick[0]
	for _, v := range pick[1:] {
		if v > maxV {
			maxV = v
		}
	}
	return maxV, true
}

func readCPUThermalZone(p Paths) (float64, bool) {
	zones, err := filepath.Glob(p.sys("class", "thermal", "thermal_zone*"))
	if err != nil || len(zones) == 0 {
		return 0, false
	}
	sort.Strings(zones)

	bestPrio := 0
	bestTemp := 0.0
	hasBest := false

	for _, z := range zones {
		typ := strings.ToLower(readTrim(filepath.Join(z, "type")))
		prio := 0
		switch {
		case typ == "x86_pkg_temp":
			prio = 3
		case strings.Contains(typ, "cpu") || strings.Contains(typ, "soc") || strings.Contains(typ, "pkg") || strings.Contains(typ, "core"):
			prio = 2
		case typ == "acpitz":
			prio = 1
		}
		if prio == 0 || prio < bestPrio {
			continue
		}
		c, ok := readMilliTemp(filepath.Join(z, "temp"))
		if !ok {
			continue
		}
		if prio > bestPrio || !hasBest || c > bestTemp {
			bestPrio = prio
			bestTemp = c
			hasBest = true
		}
	}
	return bestTemp, hasBest
}

// readGPUs collects metrics from NVIDIA GPUs (via nvidia-smi) and AMD/Intel
// GPUs exposed via Linux DRM/hwmon sysfs.
func readGPUs(p Paths) []GPU {
	var out []GPU
	hasNvidia := false
	if nv := readNvidiaGPUs(); len(nv) > 0 {
		out = append(out, nv...)
		hasNvidia = true
	}
	if sys := readSysfsGPUs(p, hasNvidia); len(sys) > 0 {
		out = append(out, sys...)
	}
	if len(out) == 0 {
		return nil
	}
	for i := range out {
		out[i].Index = i
	}
	return out
}

func runNvidiaSMI() (string, error) {
	bin, err := exec.LookPath("nvidia-smi")
	if err != nil {
		if _, statErr := os.Stat("/usr/bin/nvidia-smi"); statErr == nil {
			bin = "/usr/bin/nvidia-smi"
		} else {
			return "", err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(
		ctx,
		bin,
		"--query-gpu=index,name,temperature.gpu,utilization.gpu,memory.used,memory.total,power.draw,power.limit,fan.speed",
		"--format=csv,noheader,nounits",
	).Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func readNvidiaGPUs() []GPU {
	raw, err := nvidiaQuery()
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil
	}
	return parseNvidiaSMI(raw)
}

func parseOptFloat(s string) *float64 {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "[") || strings.EqualFold(s, "n/a") {
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return f64ptr(round1(v))
}

func parseOptMiB(s string) uint64 {
	p := parseOptFloat(s)
	if p == nil || *p < 0 {
		return 0
	}
	return uint64(math.Round(*p * 1024 * 1024))
}

func parseNvidiaSMI(raw string) []GPU {
	var out []GPU
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		cols := strings.Split(line, ",")
		if len(cols) < 9 {
			continue
		}
		temp := parseOptFloat(cols[2])
		if temp == nil || !validTempC(*temp) {
			continue
		}
		idx, _ := strconv.Atoi(strings.TrimSpace(cols[0]))
		name := strings.TrimSpace(cols[1])
		if name == "" {
			name = "NVIDIA GPU"
		}
		g := GPU{
			Index:      idx,
			Name:       name,
			Temp:       *temp,
			Util:       parseOptFloat(cols[3]),
			MemUsed:    parseOptMiB(cols[4]),
			MemTotal:   parseOptMiB(cols[5]),
			Power:      parseOptFloat(cols[6]),
			PowerLimit: parseOptFloat(cols[7]),
			Fan:        parseOptFloat(cols[8]),
		}
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out
}

func readSysfsGPUs(p Paths, skipNvidia bool) []GPU {
	cards, err := filepath.Glob(p.sys("class", "drm", "card*"))
	if err != nil || len(cards) == 0 {
		return nil
	}
	sort.Strings(cards)

	var out []GPU
	for _, card := range cards {
		base := filepath.Base(card)
		// Skip connector entries like card0-HDMI-A-1; keep only card<digits>.
		if !strings.HasPrefix(base, "card") {
			continue
		}
		if _, err := strconv.Atoi(strings.TrimPrefix(base, "card")); err != nil {
			continue
		}
		devDir := filepath.Join(card, "device")
		vendor := strings.ToLower(readTrim(filepath.Join(devDir, "vendor")))
		if vendor == "0x10de" && skipNvidia {
			continue
		}
		if vendor != "0x1002" && vendor != "0x8086" && vendor != "0x10de" {
			continue
		}

		hwmons, _ := filepath.Glob(filepath.Join(devDir, "hwmon", "hwmon*"))
		sort.Strings(hwmons)
		if len(hwmons) == 0 {
			continue
		}
		hw := hwmons[0]
		temp, ok := pickGPUHwmonTemp(hw)
		if !ok {
			continue
		}

		name := readTrim(filepath.Join(devDir, "product_name"))
		if name == "" {
			devID := strings.TrimPrefix(strings.ToLower(readTrim(filepath.Join(devDir, "device"))), "0x")
			switch vendor {
			case "0x1002":
				name = "AMD GPU"
			case "0x8086":
				name = "Intel GPU"
			case "0x10de":
				name = "NVIDIA GPU"
			}
			if devID != "" {
				name += " (" + devID + ")"
			}
		}

		g := GPU{
			Name: name,
			Temp: round1(temp),
		}
		if s := readTrim(filepath.Join(devDir, "gpu_busy_percent")); s != "" {
			if v, err := strconv.ParseFloat(s, 64); err == nil && v >= 0 && v <= 100 {
				g.Util = f64ptr(round1(v))
			}
		}
		if s := readTrim(filepath.Join(devDir, "mem_info_vram_used")); s != "" {
			if v, err := strconv.ParseUint(s, 10, 64); err == nil {
				g.MemUsed = v
			}
		}
		if s := readTrim(filepath.Join(devDir, "mem_info_vram_total")); s != "" {
			if v, err := strconv.ParseUint(s, 10, 64); err == nil {
				g.MemTotal = v
			}
		}
		if pw, ok := readMicroWatts(filepath.Join(hw, "power1_average")); ok {
			g.Power = f64ptr(round1(pw))
		} else if pw, ok := readMicroWatts(filepath.Join(hw, "power1_input")); ok {
			g.Power = f64ptr(round1(pw))
		}
		if capW, ok := readMicroWatts(filepath.Join(hw, "power1_cap")); ok && capW > 0 {
			g.PowerLimit = f64ptr(round1(capW))
		}
		if fan, ok := readPwmPercent(hw); ok {
			g.Fan = f64ptr(round1(fan))
		}
		out = append(out, g)
	}
	return out
}

func pickGPUHwmonTemp(hwDir string) (float64, bool) {
	inputs, err := filepath.Glob(filepath.Join(hwDir, "temp*_input"))
	if err != nil || len(inputs) == 0 {
		return 0, false
	}
	sort.Strings(inputs)
	var first float64
	hasFirst := false
	for _, in := range inputs {
		c, ok := readMilliTemp(in)
		if !ok {
			continue
		}
		if !hasFirst {
			first = c
			hasFirst = true
		}
		label := strings.ToLower(readTrim(strings.TrimSuffix(in, "_input") + "_label"))
		if label == "edge" || label == "gpu" || label == "composite" {
			return c, true
		}
	}
	return first, hasFirst
}

func readMicroWatts(path string) (float64, bool) {
	raw := readTrim(path)
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v / 1e6, true
}

func readPwmPercent(hwDir string) (float64, bool) {
	raw := readTrim(filepath.Join(hwDir, "pwm1"))
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || v < 0 {
		return 0, false
	}
	maxVal := 255.0
	if mRaw := readTrim(filepath.Join(hwDir, "pwm1_max")); mRaw != "" {
		if mv, err := strconv.ParseFloat(mRaw, 64); err == nil && mv > 0 {
			maxVal = mv
		}
	}
	pct := (v / maxVal) * 100.0
	if pct > 100 {
		pct = 100
	}
	return pct, true
}

func readHostGPUs(p Paths) []HostGPU {
	gpus := readGPUs(p)
	if len(gpus) == 0 {
		return nil
	}
	out := make([]HostGPU, len(gpus))
	for i, g := range gpus {
		out[i] = HostGPU{Name: g.Name, MemTotal: g.MemTotal}
	}
	return out
}
