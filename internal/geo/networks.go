package geo

import (
	_ "embed" // for networks.txt
	"fmt"
	"net/netip"
	"strings"
)

//go:generate go run networks_gen.go

// networksText lists shared networks: many places answer for one address there, so the
// address says nothing about where a request ends up.
//
//go:embed networks.txt
var networksText string

type network struct {
	name   string
	prefix netip.Prefix
}

func parseNetworks(text string) ([]network, error) {
	var out []network
	name := ""
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || line[0] == '#':
		case line[0] == '[':
			name = strings.Trim(line, "[]")
		default:
			p, err := netip.ParsePrefix(line)
			if err != nil {
				return nil, fmt.Errorf("networks.txt: %w", err)
			}
			out = append(out, network{name, p})
		}
	}
	return out, nil
}

// sharedHosts are names served by a content network or a worldwide front end.
var sharedHosts = suffixes{
	"akamai.net":                  "Akamai",
	"akamaiedge.net":              "Akamai",
	"akamaihd.net":                "Akamai",
	"akamaized.net":               "Akamai",
	"edgekey.net":                 "Akamai",
	"edgesuite.net":               "Akamai",
	"awsglobalaccelerator.com":    "AWS Global Accelerator",
	"cloudfront.net":              "Amazon CloudFront",
	"s3-accelerate.amazonaws.com": "Amazon S3 Transfer Acceleration",
	"azureedge.net":               "Azure CDN",
	"azurefd.net":                 "Azure Front Door",
	"trafficmanager.net":          "Azure Traffic Manager",
	"b-cdn.net":                   "bunny.net",
	"cloudflare.com":              "Cloudflare",
	"cloudflarestorage.com":       "Cloudflare",
	"pages.dev":                   "Cloudflare",
	"workers.dev":                 "Cloudflare",
	"cdn.digitaloceanspaces.com":  "DigitalOcean CDN",
	"fastly.net":                  "Fastly",
	"fastlylb.net":                "Fastly",
	"google-analytics.com":        "Google",
	"google.com":                  "Google",
	"googleapis.com":              "Google",
	"googletagmanager.com":        "Google",
	"googleusercontent.com":       "Google",
	"gstatic.com":                 "Google",
	"netlify.app":                 "Netlify",
	"vercel.app":                  "Vercel",
}

// sharedOrgs are parts of network owner names, in lower case, for the optional
// network-owner database.
var sharedOrgs = []string{"akamai", "bunny", "cdn77", "cdnetworks", "cloudflare", "edgecast", "edgio", "fastly", "imperva", "incapsula", "limelight"}

// googleFrontEnd serves Google's own products from many places. Google Cloud customers are
// mostly in another network that has the same owner name.
const googleFrontEnd = 15169
