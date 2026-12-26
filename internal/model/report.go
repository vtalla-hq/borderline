// Package model holds the report format and the location rules shared by every part of
// Borderline. docs/CONTRACT.md describes them.
package model

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// Schema names used in the JSON files.
const (
	ReportSchema   = "borderline.report/v1"
	SummarySchema  = "borderline.summary/v1"
	BaselineSchema = "borderline.baseline/v1"
)

const (
	notice = "This is a technical test of synthetic data on a test system, not legal advice. " +
		"A location describes where a network address appears to be, not where a vendor stores data. " +
		"Hashed, encrypted or paraphrased data can leave without being detected."
	plaintextNotice = " This run used the plain-text search, which cannot see into encoded or compressed data."
)

// Verdict is the overall result. None of the values means safe.
type Verdict string

// The verdicts.
const (
	LeaksFound      Verdict = "leaks_found"
	Incomplete      Verdict = "incomplete"
	NoLeaksObserved Verdict = "no_leaks_observed"
)

// Report is the whole report file.
type Report struct {
	Schema            string       `json:"schema"`
	GeneratedAt       time.Time    `json:"generated_at"`
	Notice            string       `json:"notice"`
	Run               Run          `json:"run"`
	Verdict           Verdict      `json:"verdict"`
	IncompleteReasons []string     `json:"incomplete_reasons"`
	Coverage          Coverage     `json:"coverage"`
	Leaks             []Leak       `json:"leaks"`
	Findings          []Finding    `json:"findings"`
	Unreadable        []Unreadable `json:"unreadable"`
}

// Run describes one test run.
type Run struct {
	ID         string     `json:"id"`
	Namespace  string     `json:"namespace"`
	Matcher    string     `json:"matcher"`
	Status     string     `json:"status"` // running, finished or failed
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

// Coverage says how much was watched.
type Coverage struct {
	Captures          int64 `json:"captures"`
	BodyBytes         int64 `json:"body_bytes"`
	Connections       int64 `json:"connections"`
	DirectConnections int64 `json:"direct_connections"`
	DroppedEvents     int64 `json:"dropped_events"`
	ProxySensors      int64 `json:"proxy_sensors"`
	EBPFSensors       int64 `json:"ebpf_sensors"`
}

// Source is the workload that sent something.
type Source struct {
	Namespace string `json:"namespace"`
	Workload  string `json:"workload"`
	Pod       string `json:"pod"`
	IP        string `json:"ip"`
}

// Destination is where it went.
type Destination struct {
	Host     string   `json:"host"`
	IP       string   `json:"ip"`
	Port     int      `json:"port"`
	Vendor   string   `json:"vendor"`
	Location Location `json:"location"`
}

// Marker names the planted value that was found.
type Marker struct {
	RunID    string `json:"run_id"`
	PersonID string `json:"person_id"`
	Value    string `json:"value"`
}

// Evidence shows where in the request the value was.
type Evidence struct {
	CaptureID  string   `json:"capture_id"`
	Method     string   `json:"method"`
	Path       string   `json:"path"`
	Part       string   `json:"part"`
	Header     string   `json:"header"`
	Steps      []string `json:"steps"`
	Offset     int64    `json:"offset"`
	Excerpt    string   `json:"excerpt"`
	JoinedWith []string `json:"joined_with"`
}

// Finding is one planted value seen leaving in one request.
type Finding struct {
	ID          string      `json:"id"`
	Fingerprint string      `json:"fingerprint"`
	Field       string      `json:"field"`
	Marker      Marker      `json:"marker"`
	Source      Source      `json:"source"`
	Destination Destination `json:"destination"`
	Evidence    Evidence    `json:"evidence"`
	FoundAt     time.Time   `json:"found_at"`
}

// Leak groups the findings that share a field, a sender and a destination.
type Leak struct {
	Fingerprint string      `json:"fingerprint"`
	New         bool        `json:"new"`
	Field       string      `json:"field"`
	Workload    string      `json:"workload"`
	Destination Destination `json:"destination"`
	People      []string    `json:"people"`
	Count       int         `json:"count"`
	FirstSeen   time.Time   `json:"first_seen"`
	FindingIDs  []string    `json:"finding_ids"`
}

// Unreadable is traffic that was seen but not searched.
type Unreadable struct {
	ID          string      `json:"id"`
	Source      Source      `json:"source"`
	Destination Destination `json:"destination"`
	Reason      string      `json:"reason"`
	Detail      string      `json:"detail"`
	CaptureID   string      `json:"capture_id"`
	SeenAt      time.Time   `json:"seen_at"`
}

// Fingerprint identifies a leak across runs. It leaves out the person, run and encoding,
// so a repeat of a known leak doesn't look new.
func Fingerprint(field, workload, host, ip string) string {
	destination := host
	if destination == "" {
		destination = ip
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{"v1", field, workload, destination}, "\x00")))
	return hex.EncodeToString(sum[:8])
}

// NewReport works out the leaks and the verdict from what a run stored.
func NewReport(now time.Time, run Run, cov Coverage, findings []Finding, unreadable []Unreadable) Report {
	r := Report{
		Schema: ReportSchema, GeneratedAt: now.UTC(), Notice: notice, Run: run, Coverage: cov,
		IncompleteReasons: gaps(run, cov, len(unreadable)),
		Leaks:             group(findings),
		// Appending to an empty slice keeps the JSON as [] rather than null.
		Findings:   append([]Finding{}, findings...),
		Unreadable: append([]Unreadable{}, unreadable...),
	}
	if run.Matcher == "plaintext" {
		r.Notice += plaintextNotice
	}
	switch {
	case len(findings) > 0:
		r.Verdict = LeaksFound
	case len(r.IncompleteReasons) > 0:
		r.Verdict = Incomplete
	default:
		r.Verdict = NoLeaksObserved
	}
	return r
}

func gaps(run Run, cov Coverage, unreadable int) []string {
	reasons := []string{}
	add := func(when bool, format string, args ...any) {
		if when {
			reasons = append(reasons, fmt.Sprintf(format, args...))
		}
	}
	add(run.Status == "running", "The run has not finished.")
	add(run.Status == "failed", "The run failed before it finished.")
	add(unreadable > 0, "%d item(s) of outgoing traffic could not be read.", unreadable)
	add(cov.DroppedEvents > 0, "Sensors lost %d event(s).", cov.DroppedEvents)
	add(cov.ProxySensors == 0, "No proxy sensor connected, so request contents were not read.")
	add(cov.EBPFSensors == 0, "No eBPF sensor connected, so traffic that skipped the proxy would not be noticed.")
	add(cov.Captures == 0, "No outgoing request was captured.")
	return reasons
}

func group(findings []Finding) []Leak {
	index := map[string]int{}
	leaks := []Leak{}
	for _, f := range findings {
		i, ok := index[f.Fingerprint]
		if !ok {
			i = len(leaks)
			index[f.Fingerprint] = i
			leaks = append(leaks, Leak{
				Fingerprint: f.Fingerprint, New: true, Field: f.Field, Workload: f.Source.Workload,
				Destination: f.Destination, People: []string{}, FirstSeen: f.FoundAt, FindingIDs: []string{},
			})
		}
		l := &leaks[i]
		l.Count++
		l.FindingIDs = append(l.FindingIDs, f.ID)
		if !slices.Contains(l.People, f.Marker.PersonID) {
			l.People = append(l.People, f.Marker.PersonID)
		}
		if f.FoundAt.Before(l.FirstSeen) {
			l.FirstSeen = f.FoundAt
		}
		// One host can answer from several places. Show the one furthest from home.
		if f.Destination.Location.distance() > l.Destination.Location.distance() {
			l.Destination = f.Destination
		}
	}
	for i := range leaks {
		slices.Sort(leaks[i].People)
	}
	slices.SortFunc(leaks, func(a, b Leak) int {
		return cmp.Or(cmp.Compare(a.Workload, b.Workload), cmp.Compare(a.Destination.Host, b.Destination.Host),
			cmp.Compare(a.Field, b.Field), cmp.Compare(a.Fingerprint, b.Fingerprint))
	})
	return leaks
}

// Baseline lists leaks that are already known and accepted.
type Baseline struct {
	Schema       string   `json:"schema"`
	Fingerprints []string `json:"fingerprints"`
}

// ReadBaseline parses a baseline file.
func ReadBaseline(r io.Reader) (Baseline, error) {
	var b Baseline
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return b, fmt.Errorf("baseline: %w", err)
	}
	if b.Schema != BaselineSchema {
		return b, errors.New("baseline: schema must be " + BaselineSchema)
	}
	return b, nil
}

// Apply marks the leaks in the baseline as not new.
func (b Baseline) Apply(r *Report) {
	for i := range r.Leaks {
		r.Leaks[i].New = !slices.Contains(b.Fingerprints, r.Leaks[i].Fingerprint)
	}
}

// Summary is the short result for the operator and CI.
type Summary struct {
	Schema     string  `json:"schema"`
	RunID      string  `json:"run_id"`
	Verdict    Verdict `json:"verdict"`
	Leaks      int     `json:"leaks"`
	NewLeaks   int     `json:"new_leaks"`
	Unreadable int     `json:"unreadable"`
}

// Summary shortens the report.
func (r Report) Summary() Summary {
	s := Summary{SummarySchema, r.Run.ID, r.Verdict, len(r.Leaks), 0, len(r.Unreadable)}
	for _, l := range r.Leaks {
		if l.New {
			s.NewLeaks++
		}
	}
	return s
}

// WriteJSON writes the report as indented JSON.
func (r Report) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(r)
}
