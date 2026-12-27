package main

import (
	"io"
	"os"

	"github.com/vtalla-hq/borderline/internal/geo"
	"github.com/vtalla-hq/borderline/internal/model"
	"github.com/vtalla-hq/borderline/internal/report"
)

// This file is where the locate lane plugs in internal/geo and internal/report.

// newLocator returns what decides where a destination is. The databases are optional files
// that the user downloads; docs of internal/geo.Options name free ones.
func newLocator() (model.Locator, error) {
	return geo.New(geo.Options{Places: os.Getenv("BORDERLINE_GEO_DB"), Owners: os.Getenv("BORDERLINE_ASN_DB")})
}

// formats are the values of `borderline report --format`.
var formats = map[string]func(model.Report, io.Writer) error{
	"json":     model.Report.WriteJSON,
	"html":     report.HTML,
	"pdf":      report.PDF,
	"baseline": report.Baseline,
}
