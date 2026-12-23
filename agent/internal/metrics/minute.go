package metrics

import (
	"sort"

	"github.com/IgorP0tatoes/besigor/agent/internal/docker"
)

// MinuteAggregator folds 10-second intervals into one record per wall-clock
// minute: averages for gauges and rates, byte totals for traffic counters.
type MinuteAggregator struct {
	bucket int64
	n      int
	secs   float64

	cpu, user, sys, iowait, steal float64
	cpuTemp                       float64
	cpuTempN                      int
	load                          [3]float64
	memUsed, buffCache, swapUsed  float64
	readBytes, wrtBytes           uint64
	net                           map[string]ifCounters
	rx, tx                        uint64
	gpus                          map[int]*gpuAcc
	containers                    map[string]*containerAcc
	last                          Sample
}

type gpuAcc struct {
	n        int
	temp     float64
	util     float64
	utilN    int
	memUsed  float64
	power    float64
	powerN   int
	fan      float64
	fanN     int
	last     GPU
}

type containerAcc struct {
	n        int
	cpu, mem float64
	rx, tx   float64
	last     docker.Container
}

// Add consumes one interval and returns a finished record when the interval
// starts a new minute.
func (a *MinuteAggregator) Add(iv Interval) (Sample, bool) {
	bucket := iv.Live.TS / 60 * 60
	var done Sample
	flushed := false
	if a.n > 0 && bucket != a.bucket {
		done, flushed = a.Flush(), true
	}
	if a.n == 0 {
		a.bucket = bucket
		a.net = map[string]ifCounters{}
		a.gpus = map[int]*gpuAcc{}
		a.containers = map[string]*containerAcc{}
	}
	for _, g := range iv.Live.GPUs {
		acc := a.gpus[g.Index]
		if acc == nil {
			acc = &gpuAcc{}
			a.gpus[g.Index] = acc
		}
		acc.n++
		acc.temp += g.Temp
		if g.Util != nil {
			acc.util += *g.Util
			acc.utilN++
		}
		acc.memUsed += float64(g.MemUsed)
		if g.Power != nil {
			acc.power += *g.Power
			acc.powerN++
		}
		if g.Fan != nil {
			acc.fan += *g.Fan
			acc.fanN++
		}
		acc.last = g
	}
	for _, c := range iv.Live.Containers {
		acc := a.containers[c.Name]
		if acc == nil {
			acc = &containerAcc{}
			a.containers[c.Name] = acc
		}
		acc.n++
		acc.cpu += c.CPU
		acc.mem += float64(c.Mem)
		acc.rx += float64(c.Rx) * iv.Seconds
		acc.tx += float64(c.Tx) * iv.Seconds
		acc.last = c
	}
	s := iv.Live
	a.n++
	a.secs += iv.Seconds
	a.cpu += s.CPU
	a.user += s.CPUUser
	a.sys += s.CPUSys
	a.iowait += s.CPUIowait
	a.steal += s.CPUSteal
	if s.CPUTemp != nil {
		a.cpuTemp += *s.CPUTemp
		a.cpuTempN++
	}
	for i := range a.load {
		a.load[i] += s.Load[i]
	}
	a.memUsed += float64(s.MemUsed)
	a.buffCache += float64(s.MemBuffCache)
	a.swapUsed += float64(s.SwapUsed)
	a.readBytes += iv.ReadBytes
	a.wrtBytes += iv.WrtBytes
	for name, d := range iv.NetBytes {
		c := a.net[name]
		c.rx += d.rx
		c.tx += d.tx
		a.net[name] = c
		if iv.Counted[name] {
			a.rx += d.rx
			a.tx += d.tx
		}
	}
	a.last = s
	return done, flushed
}

// Flush returns the record for the current minute and resets the aggregator.
func (a *MinuteAggregator) Flush() Sample {
	n := float64(a.n)
	secs := a.secs
	if secs <= 0 {
		secs = 1
	}
	out := Sample{
		TS:  a.bucket,
		CPU: round2(a.cpu / n), CPUUser: round2(a.user / n), CPUSys: round2(a.sys / n),
		CPUIowait: round2(a.iowait / n), CPUSteal: round2(a.steal / n),
		Load:    [3]float64{round2(a.load[0] / n), round2(a.load[1] / n), round2(a.load[2] / n)},
		MemUsed: uint64(a.memUsed / n), MemTotal: a.last.MemTotal, MemBuffCache: uint64(a.buffCache / n),
		SwapUsed: uint64(a.swapUsed / n), SwapTotal: a.last.SwapTotal,
		Disks:     a.last.Disks,
		DiskRead:  uint64(float64(a.readBytes) / secs),
		DiskWrite: uint64(float64(a.wrtBytes) / secs),
		Rx:        a.rx, Tx: a.tx,
		Uptime: a.last.Uptime,
	}
	if a.cpuTempN > 0 {
		out.CPUTemp = f64ptr(round1(a.cpuTemp / float64(a.cpuTempN)))
	}
	for _, name := range sortedKeys(a.net) {
		c := a.net[name]
		out.Net = append(out.Net, NetIface{Iface: name, Rx: c.rx, Tx: c.tx})
	}
	if len(a.gpus) > 0 {
		out.GPUs = make([]GPU, 0, len(a.gpus))
		for _, acc := range a.gpus {
			g := acc.last
			g.Temp = round1(acc.temp / float64(acc.n))
			g.MemUsed = uint64(acc.memUsed / float64(acc.n))
			if acc.utilN > 0 {
				g.Util = f64ptr(round1(acc.util / float64(acc.utilN)))
			} else {
				g.Util = nil
			}
			if acc.powerN > 0 {
				g.Power = f64ptr(round1(acc.power / float64(acc.powerN)))
			} else {
				g.Power = nil
			}
			if acc.fanN > 0 {
				g.Fan = f64ptr(round1(acc.fan / float64(acc.fanN)))
			} else {
				g.Fan = nil
			}
			out.GPUs = append(out.GPUs, g)
		}
		sort.Slice(out.GPUs, func(i, j int) bool { return out.GPUs[i].Index < out.GPUs[j].Index })
	}
	if len(a.containers) > 0 {
		out.Containers = make([]docker.Container, 0, len(a.containers))
		for _, acc := range a.containers {
			c := acc.last
			c.CPU = round2(acc.cpu / float64(acc.n))
			c.Mem = uint64(acc.mem / float64(acc.n))
			c.Rx, c.Tx = uint64(acc.rx), uint64(acc.tx) // bytes in the minute
			out.Containers = append(out.Containers, c)
		}
		sort.Slice(out.Containers, func(i, j int) bool { return out.Containers[i].Name < out.Containers[j].Name })
	}
	*a = MinuteAggregator{}
	return out
}
