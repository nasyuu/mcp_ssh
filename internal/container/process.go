package container

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Process is one process row reported by the container runtime's top command
// (Q104). Rows missing from the runtime output are never fabricated: an empty
// result is reported through ProcessList.Missing.
type Process struct {
	PID     int    `json:"pid"`
	PPID    int    `json:"ppid,omitempty"`
	User    string `json:"user,omitempty"`
	State   string `json:"state,omitempty"`
	Elapsed string `json:"elapsed,omitempty"`
	CPUPerc string `json:"cpu_percent,omitempty"`
	MemPerc string `json:"memory_percent,omitempty"`
	Args    string `json:"args,omitempty"`
}

// ProcessList is a process snapshot for a running container (Q104).
type ProcessList struct {
	Container   string    `json:"container"`
	Processes   []Process `json:"processes"`
	CollectedAt time.Time `json:"collected_at"`
	Missing     []string  `json:"missing,omitempty"`
}

// Processes returns the running processes of a container. Docker and nerdctl
// forward ps options through `top -eo`; Podman takes top descriptors directly.
func (c *Client) Processes(ctx context.Context, id string) (ProcessList, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return ProcessList{}, fmt.Errorf("container id is required")
	}
	var args []string
	if c.Runtime == "podman" {
		args = []string{"top", id, "pid", "ppid", "user", "stat", "etime", "pcpu", "pmem", "args"}
	} else {
		args = []string{"top", id, "-eo", "pid,ppid,user,stat,etime,pcpu,pmem,args"}
	}
	out, err := c.run(ctx, args...)
	if err != nil {
		return ProcessList{}, err
	}
	pl := ProcessList{Container: id, Processes: []Process{}, CollectedAt: time.Now().UTC()}
	for _, line := range splitLines(out) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			// Header line (PID PPID USER ...) or a non-process banner.
			continue
		}
		if len(fields) < 7 {
			return ProcessList{}, fmt.Errorf("parse container process row: expected at least 7 columns, got %d", len(fields))
		}
		ppid, err := strconv.Atoi(fields[1])
		if err != nil {
			return ProcessList{}, fmt.Errorf("parse container process %d: invalid ppid %q", pid, fields[1])
		}
		args := ""
		if len(fields) > 7 {
			args = strings.Join(fields[7:], " ")
		}
		pl.Processes = append(pl.Processes, Process{
			PID: pid, PPID: ppid, User: fields[2], State: fields[3], Elapsed: fields[4],
			CPUPerc: fields[5], MemPerc: fields[6], Args: args,
		})
	}
	if len(pl.Processes) == 0 {
		pl.Missing = []string{"processes"}
	}
	return pl, nil
}
