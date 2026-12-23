package metrics

import "github.com/IgorP0tatoes/besigor/agent/internal/docker"

// HostGPU describes a GPU reported once in HostInfo.
type HostGPU struct {
	Name     string `json:"name"`
	MemTotal uint64 `json:"memTotal,omitempty"`
}

// HostInfo describes the machine once per connection.
type HostInfo struct {
	Version  string    `json:"version"`
	Hostname string    `json:"hostname"`
	OS       string    `json:"os"`
	Kernel   string    `json:"kernel"`
	Arch     string    `json:"arch"`
	CPUModel string    `json:"cpuModel"`
	Cores    int       `json:"cores"`
	MemTotal uint64    `json:"memTotal"`
	BootTime int64     `json:"bootTime"`
	GPUs     []HostGPU `json:"gpus,omitempty"`
}

type Disk struct {
	Mount string `json:"mount"`
	Dev   string `json:"dev"`
	FS    string `json:"fs"`
	Total uint64 `json:"total"`
	Used  uint64 `json:"used"`
}

type NetIface struct {
	Iface string `json:"iface"`
	Rx    uint64 `json:"rx"`
	Tx    uint64 `json:"tx"`
}

// GPU holds live or averaged metrics for one graphics card.
type GPU struct {
	Index      int      `json:"index"`
	Name       string   `json:"name"`
	Temp       float64  `json:"temp"`
	Util       *float64 `json:"util,omitempty"`
	MemUsed    uint64   `json:"memUsed,omitempty"`
	MemTotal   uint64   `json:"memTotal,omitempty"`
	Power      *float64 `json:"power,omitempty"`
	PowerLimit *float64 `json:"powerLimit,omitempty"`
	Fan        *float64 `json:"fan,omitempty"`
}

// Sample is both the live 10s snapshot and the per-minute record.
// Live samples carry rates (bytes/s); minute records carry byte totals for rx/tx.
type Sample struct {
	TS           int64      `json:"ts"`
	CPU          float64    `json:"cpu"`
	CPUUser      float64    `json:"cpuUser"`
	CPUSys       float64    `json:"cpuSys"`
	CPUIowait    float64    `json:"cpuIowait"`
	CPUSteal     float64    `json:"cpuSteal"`
	CPUTemp      *float64   `json:"cpuTemp,omitempty"`
	Load         [3]float64 `json:"load"`
	MemUsed      uint64     `json:"memUsed"`
	MemTotal     uint64     `json:"memTotal"`
	MemBuffCache uint64     `json:"memBuffCache"`
	SwapUsed     uint64     `json:"swapUsed"`
	SwapTotal    uint64     `json:"swapTotal"`
	Disks        []Disk     `json:"disks"`
	DiskRead     uint64     `json:"diskRead"`
	DiskWrite    uint64     `json:"diskWrite"`
	Net          []NetIface `json:"net"`
	Rx           uint64     `json:"rx"`
	Tx           uint64     `json:"tx"`
	Uptime       uint64     `json:"uptime"`
	// GPUs is nil when no supported GPU telemetry is available on the host.
	GPUs []GPU `json:"gpus,omitempty"`
	// Containers is nil when Docker is not available on the host.
	Containers []docker.Container `json:"containers,omitempty"`
}
