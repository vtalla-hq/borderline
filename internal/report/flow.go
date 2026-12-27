package report

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/vtalla-hq/borderline/internal/model"
)

// The map draws one line per leak through four columns: field, service, vendor, place.
// Unreadable traffic is drawn too, starting from a box that says its contents are unknown.

const (
	nodeWidth  = 160
	columnStep = 200
	slotHeight = 16
	nodeMin    = 38
	nodeGap    = 10
	mapTop     = 26
	maxPaths   = 60
	labelRunes = 24
	subRunes   = 27
)

type flow struct {
	Width, Height int
	Columns       []column
	Lines         []line
	Hidden        int
}

type column struct {
	Name  string
	X     int
	Nodes []*node
}

type node struct {
	X, Y, Width, Height, TextX, TextY, SubY int
	Label, Sub, Full, Class                 string
	paths, used, order                      int
}

type line struct{ D, Class, Title string }

type stop struct{ label, sub, class string }

type route struct {
	stops [4]stop
	class string
}

func newFlow(r model.Report) flow {
	var routes []route
	for _, l := range r.Leaks {
		routes = append(routes, newRoute(stop{fieldName(l.Field), "", ""}, service(model.Source{Workload: l.Workload}), l.Destination, ""))
	}
	seen := map[route]bool{}
	for _, u := range r.Unreadable {
		reason := cmp.Or(reasons[u.Reason], u.Reason)
		p := newRoute(stop{"Contents unknown", visible(reason), "dark"}, service(u.Source), u.Destination, "dark ")
		if !seen[p] {
			seen[p] = true
			routes = append(routes, p)
		}
	}
	hidden := max(0, len(routes)-maxPaths)
	routes = routes[:len(routes)-hidden]
	// Keeping lines with the same end together means fewer crossings.
	slices.SortStableFunc(routes, func(a, b route) int {
		for i := 3; i >= 0; i-- {
			if c := cmp.Or(cmp.Compare(a.stops[i].class, b.stops[i].class), cmp.Compare(a.stops[i].label, b.stops[i].label),
				cmp.Compare(a.stops[i].sub, b.stops[i].sub)); c != 0 {
				return c
			}
		}
		return 0
	})

	f := flow{Width: 3*columnStep + nodeWidth + 2, Hidden: hidden}
	nodes := make([]map[stop]*node, 4)
	for c, name := range []string{"Field", "Service", "Vendor", "Place"} {
		nodes[c] = map[stop]*node{}
		col := column{Name: name, X: c * columnStep}
		for i, r := range routes {
			s := r.stops[c]
			n := nodes[c][s]
			if n == nil {
				n = &node{X: col.X, Width: nodeWidth, TextX: col.X + 8, Label: short(s.label, labelRunes), Sub: short(s.sub, subRunes), Class: s.class,
					Full: strings.TrimSpace(s.label + " " + s.sub)}
				nodes[c][s] = n
				col.Nodes = append(col.Nodes, n)
			}
			n.paths++
			n.order += i
		}
		slices.SortStableFunc(col.Nodes, func(a, b *node) int { return cmp.Compare(a.order*b.paths, b.order*a.paths) })
		y := mapTop
		for _, n := range col.Nodes {
			n.Y, n.Height = y, max(nodeMin, n.paths*slotHeight)
			n.TextY = y + n.Height/2 + 4
			if n.Sub != "" {
				n.TextY, n.SubY = y+n.Height/2-3, y+n.Height/2+11
			}
			y += n.Height + nodeGap
		}
		f.Height = max(f.Height, y)
		f.Columns = append(f.Columns, col)
	}
	for c := range f.Columns { // centre the shorter columns
		col := f.Columns[c].Nodes
		if len(col) == 0 {
			continue
		}
		last := col[len(col)-1]
		shift := (f.Height - nodeGap - last.Y - last.Height) / 2
		for _, n := range col {
			n.Y, n.TextY, n.SubY = n.Y+shift, n.TextY+shift, n.SubY+shift
		}
	}

	for _, r := range routes {
		var ys [4]int
		var labels []string
		for c, s := range r.stops {
			n := nodes[c][s]
			// Spread the lines evenly over the height of the box.
			ys[c] = n.Y + n.Height*(2*n.used+1)/(2*n.paths)
			n.used++
			labels = append(labels, s.label)
		}
		var d strings.Builder
		for c := range 3 {
			from, to := c*columnStep+nodeWidth, (c+1)*columnStep
			mid := (from + to) / 2
			_, _ = fmt.Fprintf(&d, "M%d %dC%d %d %d %d %d %d", from, ys[c], mid, ys[c], mid, ys[c+1], to, ys[c+1])
		}
		f.Lines = append(f.Lines, line{d.String(), r.class, strings.Join(labels, " > ")})
	}
	return f
}

func newRoute(first stop, workload string, d model.Destination, prefix string) route {
	vendor := stop{label: visible(d.Vendor), sub: visible(cmp.Or(d.Host, d.IP))}
	if vendor.label == "" {
		vendor = stop{label: cmp.Or(vendor.sub, "unknown address")}
	}
	l := d.Location
	end := stop{label: visible(place(l))}
	switch {
	case l.LeftCanada.Answer == model.Yes:
		end.sub, end.class = "Left Canada, "+string(l.LeftCanada.Grade), "abroad"
	case l.LeftCanada.Answer == model.No && l.LeftQuebec.Answer == model.Yes:
		end.sub, end.class = "Left Quebec only, "+string(l.LeftQuebec.Grade), "canada"
	case l.LeftCanada.Answer == model.No && l.LeftQuebec.Answer == model.No:
		end.sub, end.class = "In Quebec, "+string(l.LeftQuebec.Grade), "home"
	case l.LeftCanada.Answer == model.No:
		end.sub, end.class = "In Canada, Quebec unknown", "unknown"
	case l.LeftQuebec.Answer == model.Yes:
		end.sub, end.class = "Left Quebec, Canada unknown", "unknown"
	default:
		end = stop{"Place unknown", "", "unknown"}
	}
	end.sub = visible(end.sub)
	return route{[4]stop{first, {label: workload}, vendor, end}, prefix + end.class}
}

func short(s string, limit int) string {
	if r := []rune(s); len(r) > limit {
		return string(r[:limit-1]) + "…"
	}
	return s
}
