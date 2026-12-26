package main

import (
	"io"

	"github.com/vtalla-hq/borderline/internal/model"
)

// This file is where the locate lane plugs in internal/geo and internal/report.

// newLocator returns what decides where a destination is.
func newLocator() (model.Locator, error) {
	return model.UnknownLocator{}, nil
}

// formats are the values of `borderline report --format`.
var formats = map[string]func(model.Report, io.Writer) error{
	"json": model.Report.WriteJSON,
}
