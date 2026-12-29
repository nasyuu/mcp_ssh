package container

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// Stats is a resource snapshot for a running container (Q104). Fields that the
// runtime did not report are listed in Missing rather than defaulted silently.
type Stats struct {
	Container     string    `json:"container"`
	CPUPerc       string    `json:"cpu_percent,omitempty"`
	MemUsage      string    `json:"memory_usage,omitempty"`
	MemLimit      string    `json:"memory_limit,omitempty"`
	MemPerc       string    `json:"memory_percent,omitempty"`
	NetIO         string    `json:"network_io,omitempty"`
	BlockIO       string    `json:"block_io,omitempty"`
	PIDs          string    `json:"pids,omitempty"`
	MemUsageBytes int64     `json:"memory_usage_bytes,omitempty"`
	MemLimitBytes int64     `json:"memory_limit_bytes,omitempty"`
	CollectedAt   time.Time `json:"collected_at"`
	Missing       []string  `json:"missing,omitempty"`
}

// ContainerStats runs a one-shot stats sample for id. When the runtime does
// not report a field it is recorded in Missing.
func (c *Client) ContainerStats(ctx context.Context, id string) (Stats, error) {
	out, err := c.run(ctx, nil, "stats", "--no-stream", "--format", "{{json .}}", id)
	if err != nil {
		return Stats{}, err
	}
	lines := splitLines(out)
	st := Stats{Container: id, CollectedAt: time.Now().UTC()}
	if len(lines) == 0 {
		st.Missing = []string{"stats"}
		return st, nil
	}
	var row map[string]string
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &row); err != nil {
		return Stats{}, err
	}
	if v := row["Name"]; v != "" {
		st.Container = v
	}
	st.CPUPerc = emptyDash(row["CPUPerc"])
	if st.CPUPerc == "" {
		st.Missing = append(st.Missing, "cpu_percent")
	}
	mem, limit, _ := strings.Cut(row["MemUsage"], "/")
	st.MemUsage, st.MemLimit = strings.TrimSpace(mem), strings.TrimSpace(limit)
	if st.MemUsage == "" || st.MemLimit == "" {
		st.Missing = append(st.Missing, "memory")
	} else {
		st.MemUsageBytes, _ = parseBytes(st.MemUsage)
		st.MemLimitBytes, _ = parseBytes(st.MemLimit)
	}
	st.MemPerc = emptyDash(row["MemPerc"])
	if st.MemPerc == "" {
		st.Missing = append(st.Missing, "memory_percent")
	}
	st.NetIO = emptyDash(row["NetIO"])
	if st.NetIO == "" {
		st.Missing = append(st.Missing, "network_io")
	}
	st.BlockIO = emptyDash(row["BlockIO"])
	if st.BlockIO == "" {
		st.Missing = append(st.Missing, "block_io")
	}
	st.PIDs = emptyDash(row["PIDs"])
	if st.PIDs == "" {
		st.Missing = append(st.Missing, "pids")
	}
	return st, nil
}

func emptyDash(s string) string {
	s = strings.TrimSpace(s)
	if s == "--" || s == "N/A" {
		return ""
	}
	return s
}

var byteUnits = map[string]float64{
	"b": 1, "kb": 1e3, "mb": 1e6, "gb": 1e9, "tb": 1e12, "pb": 1e15,
	"kib": 1 << 10, "mib": 1 << 20, "gib": 1 << 30, "tib": 1 << 40, "pib": 1 << 50,
}

// parseBytes converts a human size such as "12.5MiB" to bytes.
func parseBytes(s string) (int64, error) {
	s = strings.TrimSpace(s)
	i := 0
	for i < len(s) && (s[i] == '.' || (s[i] >= '0' && s[i] <= '9')) {
		i++
	}
	num, err := strconv.ParseFloat(s[:i], 64)
	if err != nil {
		return 0, err
	}
	unit := strings.ToLower(strings.TrimSpace(s[i:]))
	mult, ok := byteUnits[unit]
	if !ok {
		if unit == "" {
			mult = 1
		} else {
			return 0, errcodeInvalid("unknown byte unit " + unit)
		}
	}
	return int64(num * mult), nil
}

type errcodeInvalid string

func (e errcodeInvalid) Error() string { return string(e) }
