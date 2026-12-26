package model

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
)

// Answer is yes, no or unknown.
type Answer string

// The answers.
const (
	Yes           Answer = "yes"
	No            Answer = "no"
	UnknownAnswer Answer = "unknown"
)

// Grade says how strong the proof behind an answer is.
type Grade string

// The grades.
const (
	Confirmed    Grade = "confirmed" // the vendor's own address names the region
	Likely       Grade = "likely"    // a location database says so
	UnknownGrade Grade = "unknown"
)

// Fact is one graded answer.
type Fact struct {
	Answer Answer `json:"answer"`
	Grade  Grade  `json:"grade"`
}

// The methods a LocationEvidence can name.
const (
	MethodVendorHostname = "vendor_hostname"
	MethodIPDatabase     = "ip_database"
	MethodNone           = "none"
)

// LocationEvidence is one reason for a location.
type LocationEvidence struct {
	Method string `json:"method"`
	Detail string `json:"detail"`
}

// Location is where a destination appears to be. Leaving Quebec and leaving Canada are
// separate facts: Ontario is outside the first border and inside the second.
type Location struct {
	Vendor     string             `json:"-"` // reported on the destination
	Country    string             `json:"country"`
	Region     string             `json:"region"`
	LeftQuebec Fact               `json:"left_quebec"`
	LeftCanada Fact               `json:"left_canada"`
	Evidence   []LocationEvidence `json:"evidence"`
}

// Locator works out where a destination is.
type Locator interface {
	Locate(ctx context.Context, host string, ip netip.Addr) (Location, error)
}

// UnknownLocation is the honest answer when nothing is known.
func UnknownLocation(why string) Location {
	unknown := Fact{UnknownAnswer, UnknownGrade}
	return Location{LeftQuebec: unknown, LeftCanada: unknown, Evidence: []LocationEvidence{{MethodNone, why}}}
}

// UnknownLocator answers unknown to everything. It stands in until internal/geo exists.
type UnknownLocator struct{}

// Locate implements Locator.
func (UnknownLocator) Locate(context.Context, string, netip.Addr) (Location, error) {
	return UnknownLocation("No location source is configured."), nil
}

var countryPattern = regexp.MustCompile(`^([A-Z]{2})?$`)

// Validate rejects locations that contradict themselves. The database has the same rules.
func (l Location) Validate() error {
	for name, f := range map[string]Fact{"left_quebec": l.LeftQuebec, "left_canada": l.LeftCanada} {
		switch f.Answer {
		case Yes, No:
			if f.Grade != Confirmed && f.Grade != Likely {
				return fmt.Errorf("%s: answer %q cannot have grade %q", name, f.Answer, f.Grade)
			}
		case UnknownAnswer:
			if f.Grade != UnknownGrade {
				return fmt.Errorf("%s: an unknown answer cannot have grade %q", name, f.Grade)
			}
		default:
			return fmt.Errorf("%s: bad answer %q", name, f.Answer)
		}
	}
	switch {
	case l.LeftCanada.Answer == Yes && l.LeftQuebec.Answer != Yes:
		return errors.New("data that left Canada has also left Quebec")
	case l.LeftQuebec.Answer == No && l.LeftCanada.Answer != No:
		return errors.New("data that stayed in Quebec has also stayed in Canada")
	case !countryPattern.MatchString(l.Country):
		return fmt.Errorf("bad country code %q", l.Country)
	case len(l.Evidence) == 0:
		return errors.New("a location needs evidence")
	}
	return nil
}

// distance ranks locations by how much they should worry someone; unknown sits between.
func (l Location) distance() int {
	rank := map[Answer]int{No: 0, UnknownAnswer: 1, Yes: 2}
	return 3*rank[l.LeftCanada.Answer] + rank[l.LeftQuebec.Answer]
}
