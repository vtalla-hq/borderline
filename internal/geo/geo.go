// Package geo works out where a destination appears to be, and how strong the proof is.
// The rules are in docs/CONTRACT.md, section 7.
package geo

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/oschwald/maxminddb-golang/v2"

	"github.com/vtalla-hq/borderline/internal/model"
)

// Options names the optional databases. Both use the MaxMind DB format (.mmdb). Without
// them, only hostnames that name a region get an answer.
type Options struct {
	Places string // address to country and province, such as DB-IP's free "IP to City Lite"
	Owners string // address to network owner, such as DB-IP's free "IP to ASN Lite"
}

// Locator implements model.Locator. It is safe for concurrent use.
type Locator struct {
	networks       []network
	places, owners *maxminddb.Reader // nil when not configured
}

// New opens the databases.
func New(o Options) (*Locator, error) {
	networks, err := parseNetworks(networksText)
	if err != nil {
		return nil, err
	}
	l := &Locator{networks: networks}
	if l.places, err = open(o.Places, "City", "Country"); err != nil {
		return nil, err
	}
	if l.owners, err = open(o.Owners, "ASN"); err != nil {
		return nil, errors.Join(err, l.Close())
	}
	return l, nil
}

// open checks the type, because the wrong file would otherwise just never find anything.
func open(path string, kinds ...string) (*maxminddb.Reader, error) {
	if path == "" {
		return nil, nil
	}
	db, err := maxminddb.Open(path)
	if err != nil {
		return nil, fmt.Errorf("location database %s: %w", path, err)
	}
	for _, kind := range kinds {
		if strings.Contains(db.Metadata.DatabaseType, kind) {
			return db, nil
		}
	}
	return nil, errors.Join(fmt.Errorf("location database %s is of type %q, need %s",
		path, db.Metadata.DatabaseType, strings.Join(kinds, " or ")), db.Close())
}

// Close releases the databases.
func (l *Locator) Close() error {
	var errs []error
	for _, db := range []*maxminddb.Reader{l.places, l.owners} {
		if db != nil {
			errs = append(errs, db.Close())
		}
	}
	return errors.Join(errs...)
}

// Locate implements model.Locator.
func (l *Locator) Locate(_ context.Context, host string, ip netip.Addr) (model.Location, error) {
	loc := l.locate(normalise(host), ip.Unmap())
	loc.Vendor = vendors.find(normalise(host))
	return loc, nil
}

func (l *Locator) locate(host string, ip netip.Addr) model.Location {
	named, isNamed := fromHost(host)
	var evidence []model.LocationEvidence
	if isNamed {
		evidence = append(evidence, named.evidence())
	}

	// Many places answer for a shared network. A region in the name then says which service
	// was meant, but not where the request went.
	shared := l.sharedNetwork(ip)
	if name := sharedHosts.find(host); shared == nil && !isNamed && name != "" {
		shared = &model.LocationEvidence{Method: model.MethodNone,
			Detail: fmt.Sprintf("%s belongs to %s, which answers from many places.", host, name)}
	}
	if shared != nil {
		out := model.UnknownLocation("")
		out.Evidence = append(evidence, *shared)
		return out
	}

	if isNamed {
		out := grade(named.place.country, named.place.province, model.Confirmed)
		out.Region, out.Evidence = named.code, evidence
		// The name wins, since databases often misplace cloud addresses. Still say so.
		if db := l.fromDatabase(ip); contradicts(out.LeftCanada, db.LeftCanada) || contradicts(out.LeftQuebec, db.LeftQuebec) {
			out.Evidence = append(out.Evidence, db.Evidence...)
			out.Evidence = append(out.Evidence, model.LocationEvidence{Method: model.MethodNone,
				Detail: "The hostname and the database disagree. The hostname is used, because it is the provider's own statement."})
		}
		return out
	}
	return l.fromDatabase(ip)
}

func contradicts(a, b model.Fact) bool {
	return a.Answer != b.Answer && a.Answer != model.UnknownAnswer && b.Answer != model.UnknownAnswer
}

func (m match) evidence() model.LocationEvidence {
	who, whose := "The vendor's own address names region "+m.code, "used by major cloud providers for"
	if m.provider != "" {
		who, whose = "The address is a regional "+m.provider+" address naming "+m.code, "which "+m.provider+" places in"
	}
	where := m.place.country
	if m.place.province != "" {
		where = m.place.city + ", " + m.place.province + ", Canada"
	}
	return model.LocationEvidence{Method: model.MethodVendorHostname, Detail: fmt.Sprintf("%s, %s %s.", who, whose, where)}
}

// grade turns a place into the two answers. An unknown province in Canada leaves the
// Quebec question open.
func grade(country, province string, g model.Grade) model.Location {
	yes, no := model.Fact{Answer: model.Yes, Grade: g}, model.Fact{Answer: model.No, Grade: g}
	out := model.Location{Country: country, LeftQuebec: yes, LeftCanada: yes}
	if country == "CA" {
		out.LeftCanada = no
		switch province {
		case quebec:
			out.LeftQuebec = no
		case "":
			out.LeftQuebec = model.Fact{Answer: model.UnknownAnswer, Grade: model.UnknownGrade}
		}
	}
	return out
}

// sharedNetwork returns evidence if ip is in a network that answers from many places.
func (l *Locator) sharedNetwork(ip netip.Addr) *model.LocationEvidence {
	if !ip.IsValid() {
		return nil
	}
	for _, n := range l.networks {
		if n.prefix.Contains(ip) {
			return &model.LocationEvidence{Method: model.MethodNone,
				Detail: fmt.Sprintf("%s is in a published %s network, which answers from many places.", ip, n.name)}
		}
	}
	if l.owners == nil {
		return nil
	}
	var owner struct {
		Number uint   `maxminddb:"autonomous_system_number"`
		Name   string `maxminddb:"autonomous_system_organization"`
	}
	if err := l.owners.Lookup(ip).Decode(&owner); err != nil {
		return &model.LocationEvidence{Method: model.MethodNone, Detail: "The network owner lookup failed: " + err.Error()}
	}
	isShared := owner.Number == googleFrontEnd
	for _, name := range sharedOrgs {
		isShared = isShared || strings.Contains(strings.ToLower(owner.Name), name)
	}
	if !isShared {
		return nil
	}
	return &model.LocationEvidence{Method: model.MethodIPDatabase,
		Detail: fmt.Sprintf("%s is in network AS%d (%s), which answers from many places. %s", ip, owner.Number, owner.Name, source(l.owners))}
}

// record is the part of the MaxMind City and Country layout that is needed here.
type record struct {
	Country struct {
		Code string `maxminddb:"iso_code"`
	} `maxminddb:"country"`
	Subdivisions []struct {
		Code  string            `maxminddb:"iso_code"`
		Names map[string]string `maxminddb:"names"`
	} `maxminddb:"subdivisions"`
	Traits struct {
		Anycast bool `maxminddb:"is_anycast"`
	} `maxminddb:"traits"`
}

var countryCode = regexp.MustCompile(`^[A-Z]{2}$`)

// notCountries are codes that some databases use for a region, a proxy or no country.
var notCountries = map[string]bool{"A1": true, "A2": true, "AP": true, "EU": true, "O1": true, "XX": true, "ZZ": true}

func (l *Locator) fromDatabase(ip netip.Addr) model.Location {
	switch {
	case !ip.IsValid():
		return model.UnknownLocation("The hostname names no known region, and there is no IP address to look up.")
	case ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast():
		return model.UnknownLocation(ip.String() + " is not a public address, so it has no known place.")
	case l.places == nil:
		return model.UnknownLocation("The hostname names no known region, and no location database is configured.")
	}
	var r record
	if err := l.places.Lookup(ip).Decode(&r); err != nil {
		return model.UnknownLocation("The location database lookup failed: " + err.Error())
	}
	country := r.Country.Code
	switch {
	case !countryCode.MatchString(country) || notCountries[country]:
		return model.UnknownLocation(fmt.Sprintf("%s has no country in the location database. %s", ip, source(l.places)))
	case r.Traits.Anycast:
		return model.UnknownLocation(fmt.Sprintf("The location database marks %s as anycast: many places answer for it. %s", ip, source(l.places)))
	}
	region := ""
	if len(r.Subdivisions) > 0 {
		region = r.Subdivisions[0].Names["en"]
		if region == "" {
			region = r.Subdivisions[0].Code
		}
	}
	known := ""
	if country == "CA" {
		if known = provinces[strings.ToLower(region)]; known != "" {
			region = known
		}
	}
	out := grade(country, known, model.Likely)
	out.Region = region
	where := country
	if region != "" {
		where = region + ", " + country
	}
	out.Evidence = []model.LocationEvidence{{Method: model.MethodIPDatabase,
		Detail: fmt.Sprintf("The location database places %s in %s. %s", ip, where, source(l.places))}}
	return out
}

// provinces maps the spellings databases use. An unexpected one must not count as "not Quebec".
var provinces = func() map[string]string {
	out := map[string]string{"québec": quebec, "newfoundland": "Newfoundland and Labrador", "yukon territory": "Yukon"}
	for code, name := range map[string]string{
		"ab": "Alberta", "bc": "British Columbia", "mb": "Manitoba", "nb": "New Brunswick", "nl": "Newfoundland and Labrador",
		"ns": "Nova Scotia", "nt": "Northwest Territories", "nu": "Nunavut", "on": "Ontario", "pe": "Prince Edward Island",
		"qc": quebec, "sk": "Saskatchewan", "yt": "Yukon",
	} {
		out[code], out[strings.ToLower(name)] = name, name
	}
	return out
}()

// source names a database and its age. DB-IP's licence asks for the credit.
func source(db *maxminddb.Reader) string {
	name, _, _ := strings.Cut(db.Metadata.DatabaseType, " ")
	built := time.Unix(int64(db.Metadata.BuildEpoch), 0).UTC().Format(time.DateOnly) //nolint:gosec // a date
	if strings.HasPrefix(name, "DBIP") {
		return fmt.Sprintf("Source: %s, built %s. IP Geolocation by DB-IP (https://db-ip.com).", name, built)
	}
	return fmt.Sprintf("Source: %s, built %s.", name, built)
}
