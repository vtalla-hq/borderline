// Package report turns the report JSON into a self-contained HTML page and a PDF.
//
// Everything in a report except the numbers may come from captured traffic, so all of it is
// treated as hostile: it is escaped by html/template, invisible characters are made visible,
// and the page forbids scripts and network access.
package report

import (
	"cmp"
	"crypto/sha256"
	_ "embed" // for the page and its style
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vtalla-hq/borderline/internal/model"
)

var (
	//go:embed page.html
	pageSource string
	//go:embed style.css
	style string

	page = template.Must(template.New("page").Parse(pageSource))
)

// maxFindings is how many occurrences of one leak are printed. The JSON has them all.
const maxFindings = 5

// Baseline writes a baseline file that accepts every leak in the report, so that a later
// run with --baseline fails only on new ones.
func Baseline(r model.Report, w io.Writer) error {
	b := model.Baseline{Schema: model.BaselineSchema, Fingerprints: []string{}}
	for _, l := range r.Leaks {
		b.Fingerprints = append(b.Fingerprints, l.Fingerprint)
	}
	slices.Sort(b.Fingerprints)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(b)
}

type view struct {
	Head              template.HTML
	Notice            string
	Run               model.Run
	Started, Finished string
	Generated         string
	Headline, Advice  string
	New               int
	Leaks             []leakView
	Unreadable        []unreadableView
	Borders           []border
	Reasons           []string
	Map               flow
	Coverage          model.Coverage
	DBIP              bool
}

type leakView struct {
	New             bool
	Fingerprint     string
	Field, Workload string
	To              destView
	Count           int
	People          string
	FirstSeen       string
	Findings        []findingView
	More            int
}

type destView struct {
	Vendor, Address, IP string
	Place               string
	Quebec, Canada      factView
	Evidence            []string
}

type factView struct{ Class, Text string }

type findingView struct {
	Person, When, Where, IP string
	Steps                   string
	Offset                  int64
	Excerpt                 []piece
	Joined                  int
}

type unreadableView struct {
	Workload, Reason, Detail, When string
	To                             destView
}

// border counts the leaks on each side of one border.
type border struct {
	Name                                     string
	LeftConfirmed, LeftLikely, Unknown, Stay int
}

// HTML writes the report as one page that needs no other file.
func HTML(r model.Report, w io.Writer) error {
	// The policy is a second wall behind the escaping. The browser runs no script at all and
	// accepts only this exact style.
	sum := sha256.Sum256([]byte(style))
	policy := "default-src 'none'; style-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'; base-uri 'none'; form-action 'none'"
	v := view{
		Head:   template.HTML(`<meta http-equiv="Content-Security-Policy" content="` + policy + `">` + "\n<style>" + style + "</style>"), //nolint:gosec // constants only
		Notice: visible(r.Notice), Run: r.Run, Started: stamp(r.Run.StartedAt), Finished: "not finished", Generated: stamp(r.GeneratedAt),
		New: r.Summary().NewLeaks, Coverage: r.Coverage, Map: newFlow(r),
	}
	v.Run.ID, v.Run.Namespace, v.Run.Matcher, v.Run.Status = visible(v.Run.ID), visible(v.Run.Namespace), visible(v.Run.Matcher), visible(v.Run.Status)
	if r.Run.FinishedAt != nil {
		v.Finished = "finished " + stamp(*r.Run.FinishedAt)
	}
	switch {
	case r.Verdict == model.LeaksFound || len(r.Leaks) > 0:
		v.Headline, v.Advice = "Leaks found", "Planted customer data left the cluster."
	case r.Verdict == model.NoLeaksObserved:
		v.Headline, v.Advice = "No leaks observed", "This is not proof of safety. It covers only what the app did during this run."
	default:
		v.Headline, v.Advice = "Incomplete", "No leak was found, but part of the traffic was not checked. Do not read this as a pass."
	}
	for _, reason := range r.IncompleteReasons {
		v.Reasons = append(v.Reasons, visible(reason))
	}

	quebec, canada := border{Name: "Quebec"}, border{Name: "Canada"}
	byPrint := map[string][]model.Finding{}
	for _, f := range r.Findings {
		byPrint[f.Fingerprint] = append(byPrint[f.Fingerprint], f)
	}
	for _, l := range r.Leaks {
		quebec.add(l.Destination.Location.LeftQuebec)
		canada.add(l.Destination.Location.LeftCanada)
		v.Leaks = append(v.Leaks, newLeak(l, byPrint[l.Fingerprint]))
	}
	v.Borders = []border{quebec, canada}
	for _, u := range r.Unreadable {
		reason, ok := reasons[u.Reason]
		if !ok {
			reason = u.Reason
		}
		v.Unreadable = append(v.Unreadable, unreadableView{service(u.Source), visible(reason), visible(u.Detail), stamp(u.SeenAt), newDest(u.Destination)})
	}
	v.DBIP = usesDBIP(r)
	return page.Execute(w, v)
}

func newLeak(l model.Leak, findings []model.Finding) leakView {
	v := leakView{New: l.New, Fingerprint: visible(l.Fingerprint), Field: fieldName(l.Field), Workload: service(model.Source{Workload: l.Workload}),
		To: newDest(l.Destination), Count: l.Count, People: visible(strings.Join(l.People, ", ")), FirstSeen: stamp(l.FirstSeen)}
	for i, f := range findings {
		if i == maxFindings {
			v.More = len(findings) - maxFindings
			break
		}
		e := f.Evidence
		where := "body"
		switch e.Part {
		case "url":
			where = "URL"
		case "header":
			where = "header " + e.Header
		}
		v.Findings = append(v.Findings, findingView{
			Person: visible(f.Marker.PersonID), When: stamp(f.FoundAt), IP: visible(f.Destination.IP),
			Where:  visible(e.Method + " " + maskPath(e.Path, f) + ", " + where),
			Steps:  visible(strings.Join(e.Steps, " > ")),
			Offset: e.Offset, Excerpt: redact(e.Excerpt, f), Joined: len(e.JoinedWith),
		})
	}
	return v
}

func newDest(d model.Destination) destView {
	name := cmp.Or(d.Host, d.IP, "unknown address")
	v := destView{Vendor: visible(d.Vendor), Address: visible(net.JoinHostPort(name, strconv.Itoa(d.Port))), IP: visible(d.IP),
		Place: visible(place(d.Location)), Quebec: newFact(d.Location.LeftQuebec), Canada: newFact(d.Location.LeftCanada)}
	for _, e := range d.Location.Evidence {
		v.Evidence = append(v.Evidence, visible(e.Detail))
	}
	return v
}

func newFact(f model.Fact) factView {
	switch f.Answer {
	case model.Yes:
		return factView{"yes", "Yes, " + visible(string(f.Grade))}
	case model.No:
		return factView{"no", "No, " + visible(string(f.Grade))}
	}
	return factView{"unknown", "Unknown"}
}

func (b *border) add(f model.Fact) {
	switch {
	case f.Answer == model.Yes && f.Grade == model.Confirmed:
		b.LeftConfirmed++
	case f.Answer == model.Yes:
		b.LeftLikely++
	case f.Answer == model.No:
		b.Stay++
	default:
		b.Unknown++
	}
}

func place(l model.Location) string {
	switch {
	case l.Region != "" && l.Country != "":
		return l.Region + ", " + l.Country
	case l.Country != "" || l.Region != "":
		return l.Country + l.Region
	}
	return "Unknown"
}

var fields = map[string]string{"sin": "social insurance number"}

func fieldName(f string) string {
	return visible(cmp.Or(fields[f], strings.ReplaceAll(f, "_", " ")))
}

func service(s model.Source) string {
	return visible(cmp.Or(s.Workload, s.Pod, s.IP, "unknown service"))
}

var reasons = map[string]string{
	"bypassed_proxy":       "Skipped the proxy",
	"tls_not_intercepted":  "Encryption could not be opened",
	"unsupported_protocol": "Protocol not supported",
	"truncated":            "Only partly read",
	"not_decoded":          "Encoding not decoded",
	"limit_reached":        "Size or depth limit reached",
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	return t.UTC().Format("2006-01-02 15:04:05 UTC")
}

// usesDBIP says whether the page needs the link that DB-IP's licence asks for.
func usesDBIP(r model.Report) bool {
	credited := func(d model.Destination) bool {
		return slices.ContainsFunc(d.Location.Evidence, func(e model.LocationEvidence) bool { return strings.Contains(e.Detail, "DB-IP") })
	}
	return slices.ContainsFunc(r.Findings, func(f model.Finding) bool { return credited(f.Destination) }) ||
		slices.ContainsFunc(r.Unreadable, func(u model.Unreadable) bool { return credited(u.Destination) })
}

// Plural is used by the page.
func (v view) Plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}
