package metrics

import (
	"os"
	"path/filepath"
	"testing"
)

func writeTempFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadCPUTempCoretempAndPriority(t *testing.T) {
	sys := t.TempDir()
	// Lower priority acpitz sensor
	writeTempFile(t, filepath.Join(sys, "class/hwmon/hwmon0/name"), "acpitz\n")
	writeTempFile(t, filepath.Join(sys, "class/hwmon/hwmon0/temp1_input"), "27800\n")
	// Higher priority coretemp with Package + cores
	writeTempFile(t, filepath.Join(sys, "class/hwmon/hwmon1/name"), "coretemp\n")
	writeTempFile(t, filepath.Join(sys, "class/hwmon/hwmon1/temp1_label"), "Package id 0\n")
	writeTempFile(t, filepath.Join(sys, "class/hwmon/hwmon1/temp1_input"), "54250\n")
	writeTempFile(t, filepath.Join(sys, "class/hwmon/hwmon1/temp2_label"), "Core 0\n")
	writeTempFile(t, filepath.Join(sys, "class/hwmon/hwmon1/temp2_input"), "51000\n")

	got := readCPUTemp(Paths{Sys: sys})
	if got == nil || *got != 54.3 {
		t.Fatalf("expected 54.3, got %v", got)
	}
}

func TestReadCPUTempAMDAndThermalFallback(t *testing.T) {
	sys := t.TempDir()
	writeTempFile(t, filepath.Join(sys, "class/hwmon/hwmon0/name"), "k10temp\n")
	writeTempFile(t, filepath.Join(sys, "class/hwmon/hwmon0/temp1_label"), "Tctl\n")
	writeTempFile(t, filepath.Join(sys, "class/hwmon/hwmon0/temp1_input"), "61500\n")
	writeTempFile(t, filepath.Join(sys, "class/hwmon/hwmon0/temp3_label"), "Tccd1\n")
	writeTempFile(t, filepath.Join(sys, "class/hwmon/hwmon0/temp3_input"), "58000\n")

	if got := readCPUTemp(Paths{Sys: sys}); got == nil || *got != 61.5 {
		t.Fatalf("expected 61.5, got %v", got)
	}

	// Fallback to thermal_zone when hwmon is empty
	sys2 := t.TempDir()
	writeTempFile(t, filepath.Join(sys2, "class/thermal/thermal_zone0/type"), "acpitz\n")
	writeTempFile(t, filepath.Join(sys2, "class/thermal/thermal_zone0/temp"), "42000\n")
	writeTempFile(t, filepath.Join(sys2, "class/thermal/thermal_zone1/type"), "x86_pkg_temp\n")
	writeTempFile(t, filepath.Join(sys2, "class/thermal/thermal_zone1/temp"), "49600\n")

	if got := readCPUTemp(Paths{Sys: sys2}); got == nil || *got != 49.6 {
		t.Fatalf("expected 49.6, got %v", got)
	}

	// No sensors -> nil
	if got := readCPUTemp(Paths{Sys: t.TempDir()}); got != nil {
		t.Fatalf("expected nil, got %v", *got)
	}
}

func TestParseNvidiaSMI(t *testing.T) {
	raw := "0, NVIDIA P104-100, 38, 12, 1024, 8192, 42.50, 135.00, 37\n" +
		"1, NVIDIA Tesla P100, 51, 0, 512, 16384, 78.2, 250.0, [N/A]\n"
	gpus := parseNvidiaSMI(raw)
	if len(gpus) != 2 {
		t.Fatalf("expected 2 gpus, got %d", len(gpus))
	}
	g0 := gpus[0]
	if g0.Name != "NVIDIA P104-100" || g0.Temp != 38 || g0.Util == nil || *g0.Util != 12 {
		t.Fatalf("unexpected gpu 0: %+v", g0)
	}
	if g0.MemUsed != 1024*1024*1024 || g0.MemTotal != 8192*1024*1024 {
		t.Fatalf("unexpected memory bytes: %d / %d", g0.MemUsed, g0.MemTotal)
	}
	if g0.Power == nil || *g0.Power != 42.5 || g0.PowerLimit == nil || *g0.PowerLimit != 135 || g0.Fan == nil || *g0.Fan != 37 {
		t.Fatalf("unexpected power/fan: %+v", g0)
	}
	g1 := gpus[1]
	if g1.Util == nil || *g1.Util != 0 || g1.Fan != nil {
		t.Fatalf("expected util=0 and fan=nil on passive gpu, got %+v", g1)
	}
}

func TestReadSysfsGPUsAMD(t *testing.T) {
	sys := t.TempDir()
	dev := filepath.Join(sys, "class/drm/card0/device")
	hw := filepath.Join(dev, "hwmon/hwmon2")
	writeTempFile(t, filepath.Join(dev, "vendor"), "0x1002\n")
	writeTempFile(t, filepath.Join(dev, "product_name"), "AMD Radeon RX 6600\n")
	writeTempFile(t, filepath.Join(dev, "gpu_busy_percent"), "24\n")
	writeTempFile(t, filepath.Join(dev, "mem_info_vram_used"), "2147483648\n")
	writeTempFile(t, filepath.Join(dev, "mem_info_vram_total"), "8589934592\n")
	writeTempFile(t, filepath.Join(hw, "temp1_label"), "edge\n")
	writeTempFile(t, filepath.Join(hw, "temp1_input"), "47000\n")
	writeTempFile(t, filepath.Join(hw, "power1_average"), "32500000\n")
	writeTempFile(t, filepath.Join(hw, "power1_cap"), "132000000\n")
	writeTempFile(t, filepath.Join(hw, "pwm1"), "128\n")
	// Connector symlink-like dir should be ignored
	writeTempFile(t, filepath.Join(sys, "class/drm/card0-HDMI-A-1/status"), "disconnected\n")

	gpus := readSysfsGPUs(Paths{Sys: sys}, false)
	if len(gpus) != 1 {
		t.Fatalf("expected 1 amd gpu, got %d", len(gpus))
	}
	g := gpus[0]
	if g.Name != "AMD Radeon RX 6600" || g.Temp != 47 || g.Util == nil || *g.Util != 24 || g.Power == nil || *g.Power != 32.5 || g.PowerLimit == nil || *g.PowerLimit != 132 {
		t.Fatalf("unexpected amd gpu: %+v", g)
	}
	if g.Fan == nil || *g.Fan < 50 || *g.Fan > 50.5 {
		t.Fatalf("unexpected fan pct: %v", g.Fan)
	}
}

func TestMinuteAggregatorTempAndGPU(t *testing.T) {
	var agg MinuteAggregator
	agg.Add(Interval{
		Seconds: 10,
		Live: Sample{
			TS:      1200,
			CPUTemp: f64ptr(50.0),
			GPUs: []GPU{{
				Index: 0, Name: "GPU0", Temp: 40.0, Util: f64ptr(10),
				MemUsed: 1000, MemTotal: 8000, Power: f64ptr(30), PowerLimit: f64ptr(135), Fan: f64ptr(20),
			}},
		},
	})
	agg.Add(Interval{
		Seconds: 10,
		Live: Sample{
			TS:      1210,
			CPUTemp: f64ptr(60.0),
			GPUs: []GPU{{
				Index: 0, Name: "GPU0", Temp: 50.0, Util: f64ptr(30),
				MemUsed: 3000, MemTotal: 8000, Power: f64ptr(50), PowerLimit: f64ptr(135), Fan: f64ptr(40),
			}},
		},
	})
	rec := agg.Flush()
	if rec.CPUTemp == nil || *rec.CPUTemp != 55.0 {
		t.Fatalf("expected cpuTemp 55.0, got %v", rec.CPUTemp)
	}
	if len(rec.GPUs) != 1 {
		t.Fatalf("expected 1 gpu, got %d", len(rec.GPUs))
	}
	g := rec.GPUs[0]
	if g.Temp != 45.0 || *g.Util != 20.0 || g.MemUsed != 2000 || *g.Power != 40.0 || *g.Fan != 30.0 {
		t.Fatalf("unexpected averaged gpu: %+v", g)
	}
}
