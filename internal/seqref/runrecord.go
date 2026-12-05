package seqref

import "time"

const RunRecordVersion = 1

type RunInput struct {
	Role   string `json:"role"`
	Ref    string `json:"ref,omitempty"`
	Name   string `json:"name,omitempty"`
	Digest string `json:"digest,omitempty"`
}

type RunOutput struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
	Bytes  int64  `json:"bytes"`
}

// RunRecord is the versioned provenance contract shared with web integrators
// such as LabFlux (ADR 0008). It carries no sequence data, output contents,
// internal vault URLs, or local filesystem paths.
type RunRecord struct {
	Version          int               `json:"version"`
	ID               string            `json:"id"`
	Action           string            `json:"action"`
	Inputs           []RunInput        `json:"inputs"`
	Outputs          []RunOutput       `json:"outputs"`
	Params           map[string]string `json:"params,omitempty"`
	Command          string            `json:"command"`
	GenomeHubVersion string            `json:"genomehub_version"`
	StartedAt        time.Time         `json:"started_at"`
	FinishedAt       time.Time         `json:"finished_at"`
	ExitCode         int               `json:"exit_code"`
	Error            string            `json:"error,omitempty"`
}
