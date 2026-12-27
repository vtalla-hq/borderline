package geo

import (
	"net/netip"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// suffixes maps domain endings to names.
type suffixes map[string]string

// find returns the entry for the longest ending of host, at label borders only, so
// "amazonaws.com.attacker.example" and "notamazonaws.com" match nothing.
func (s suffixes) find(host string) string {
	for {
		if name, ok := s[host]; ok {
			return name
		}
		_, rest, ok := strings.Cut(host, ".")
		if !ok {
			return ""
		}
		host = rest
	}
}

// normalise returns host in the form used for comparisons, or "" if it is not a name.
func normalise(host string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return ""
	}
	return host
}

// position says where a provider puts the region in its names.
type position int

const (
	// below: directly before the suffix, with another label in front, as in
	// name.REGION.example.com. On many of these domains name.example.com is also valid and
	// chosen by the customer, so a region with nothing in front proves nothing.
	below position = iota
	// alone: directly before the suffix. The provider picks that label.
	alone
	// prefix: the label directly before the suffix starts with the region and a hyphen.
	prefix
)

type rule struct {
	suffix   string
	provider string
	at       position
	regions  map[string]place
}

var rules = []rule{
	{"amazoncognito.com", "AWS", below, awsRegions},
	{"api.aws", "AWS", below, awsRegions},
	{"awsapprunner.com", "AWS", below, awsRegions},
	{"elasticbeanstalk.com", "AWS", below, awsRegions},
	{"on.aws", "AWS", below, awsRegions},

	{"azmk8s.io", "Azure", below, azureRegions},
	{"azurecontainerapps.io", "Azure", below, azureRegions},
	{"azurewebsites.net", "Azure", below, azureRegions},
	{"batch.azure.com", "Azure", below, azureRegions},
	{"cloudapp.azure.com", "Azure", below, azureRegions},
	{"eventgrid.azure.net", "Azure", below, azureRegions},
	{"kusto.windows.net", "Azure", below, azureRegions},
	{"logic.azure.com", "Azure", below, azureRegions},
	{"api.cognitive.microsoft.com", "Azure", alone, azureRegions},
	{"in.applicationinsights.azure.com", "Azure", alone, azureRegions},
	{"stt.speech.microsoft.com", "Azure", alone, azureRegions},
	{"tts.speech.microsoft.com", "Azure", alone, azureRegions},

	{"cloudfunctions.net", "Google Cloud", prefix, googleRegions},
	{"googleapis.com", "Google Cloud", prefix, googleRegions},
	{"pkg.dev", "Google Cloud", prefix, googleRegions},
	{"firebasedatabase.app", "Google Cloud", below, googleRegions},
	{"rep.googleapis.com", "Google Cloud", below, googleRegions},
	{"run.app", "Google Cloud", below, googleRegions},

	{"digitaloceanspaces.com", "DigitalOcean", alone, digitalOceanRegions},
	{"oci.oraclecloud.com", "Oracle Cloud", below, oracleRegions},
	{"oraclecloud.com", "Oracle Cloud", below, oracleRegions},
}

// tenantDomains are cloud domains where customers choose labels, and where the public
// suffix list does not always say so. Only the rules above may read a region from them.
var tenantDomains = suffixes{
	"amazonaws.com": "AWS", "amazonaws.com.cn": "AWS", "api.aws": "AWS",
	"azure.com": "Azure", "azure.net": "Azure", "microsoft.com": "Azure", "windows.net": "Azure",
	"appspot.com": "Google Cloud", "gateway.dev": "Google Cloud",
}

type match struct {
	provider string // empty when the region code is on the vendor's own domain
	code     string
	place    place
}

// fromHost reads the region out of a normalised hostname. It would rather miss a region
// than believe a label that a customer could have picked.
func fromHost(host string) (match, bool) {
	for _, suffix := range []string{".amazonaws.com", ".amazonaws.com.cn"} {
		if rest, ok := strings.CutSuffix(host, suffix); ok {
			code := awsCode(strings.Split(rest, "."))
			p, ok := awsRegions[code]
			return match{"AWS", code, p}, ok
		}
	}
	known := tenantDomains.find(host) != "" || sharedHosts.find(host) != ""
	for _, r := range rules {
		rest, ok := strings.CutSuffix(host, "."+r.suffix)
		if !ok {
			continue
		}
		known = true
		labels := strings.Split(rest, ".")
		if r.at == below && len(labels) < 2 {
			continue
		}
		code := labels[len(labels)-1]
		if r.at == prefix {
			for c, p := range r.regions {
				if strings.HasPrefix(code, c+"-") {
					return match{r.provider, c, p}, true
				}
			}
			continue
		}
		if _, ok := r.regions[code]; !ok && r.provider == "Azure" {
			// Azure numbers its deployments, as in canadacentral-01.
			if name, number, ok := strings.Cut(code, "-"); ok && strings.Trim(number, "0123456789") == "" {
				code = name
			}
		}
		if p, ok := r.regions[code]; ok {
			return match{r.provider, code, p}, true
		}
	}
	if known {
		return match{}, false
	}
	return fromVendorHost(host)
}

// awsServices are services whose names go after the region, as in
// name.REGION.elb.amazonaws.com.
var awsServices = map[string]bool{
	"aoss": true, "cache": true, "compute": true, "docdb": true, "eks": true, "elb": true, "es": true,
	"neptune": true, "rds": true, "redshift": true, "vpce": true,
}

// awsCode finds the region in the labels before amazonaws.com. Labels further left are
// chosen by customers: a bucket may be called ca-central-1.
func awsCode(labels []string) string {
	last := labels[len(labels)-1]
	if last == "compute-1" { // the old form for EC2 in us-east-1
		return "us-east-1"
	}
	if awsServices[last] {
		if len(labels) < 3 {
			return ""
		}
		return labels[len(labels)-2]
	}
	for _, p := range []string{"s3-website-", "s3-"} {
		if code, ok := strings.CutPrefix(last, p); ok {
			return code
		}
	}
	if len(labels) < 2 {
		return ""
	}
	return last
}

// fromVendorHost looks for a cloud region code used as a whole label on a vendor's own
// domain, as in logs.ca-central-1.vendor.example. Short labels such as "ca", "us" or "eu" are ignored:
// "ca" can be Canada, California or a certificate authority. The code must have a label in
// front, because REGION.vendor.example could be the name of a customer's account.
func fromVendorHost(host string) (match, bool) {
	domain, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return match{}, false
	}
	rest, ok := strings.CutSuffix(host, "."+domain)
	if !ok {
		return match{}, false
	}
	for cloud := range tenantDomains {
		if strings.Contains(rest+".", cloud+".") {
			return match{}, false // dressed up as a cloud address, as in s3.REGION.amazonaws.com.vendor.example
		}
	}
	var found match
	for i, label := range strings.Split(rest, ".") {
		p, ok := allRegions[label]
		if !ok || i == 0 {
			continue
		}
		if found.code != "" && found.place != p {
			return match{}, false // two regions in one name: no telling which is meant
		}
		found = match{"", label, p}
	}
	return found, found.code != ""
}

// vendors names the companies behind well-known domains.
var vendors = suffixes{
	"amazonaws.com": "Amazon Web Services", "amazonaws.com.cn": "Amazon Web Services", "amazoncognito.com": "Amazon Web Services",
	"api.aws": "Amazon Web Services", "awsapprunner.com": "Amazon Web Services", "awsglobalaccelerator.com": "Amazon Web Services",
	"cloudfront.net": "Amazon Web Services", "elasticbeanstalk.com": "Amazon Web Services", "on.aws": "Amazon Web Services",
	"anthropic.com":     "Anthropic",
	"cloudflare.com":    "Cloudflare",
	"datadoghq.com":     "Datadog",
	"datadoghq.eu":      "Datadog",
	"ddog-gov.com":      "Datadog",
	"azmk8s.io":         "Microsoft Azure",
	"azure.com":         "Microsoft Azure",
	"azure.net":         "Microsoft Azure",
	"azurewebsites.net": "Microsoft Azure", "azurecontainerapps.io": "Microsoft Azure", "azureedge.net": "Microsoft Azure",
	"azurefd.net": "Microsoft Azure", "windows.net": "Microsoft Azure", "microsoft.com": "Microsoft",
	"cloudfunctions.net": "Google Cloud", "run.app": "Google Cloud", "pkg.dev": "Google Cloud", "appspot.com": "Google Cloud",
	"firebasedatabase.app": "Google Firebase", "firebaseio.com": "Google Firebase", "googleapis.com": "Google",
	"google-analytics.com": "Google Analytics", "googletagmanager.com": "Google Tag Manager",
	"digitaloceanspaces.com": "DigitalOcean",
	"honeycomb.io":           "Honeycomb",
	"hooks.slack.com":        "Slack",
	"intercom.io":            "Intercom",
	"mixpanel.com":           "Mixpanel",
	"newrelic.com":           "New Relic",
	"nr-data.net":            "New Relic",
	"openai.com":             "OpenAI",
	"oraclecloud.com":        "Oracle Cloud",
	"posthog.com":            "PostHog",
	"segment.io":             "Segment",
	"sendgrid.com":           "SendGrid",
	"sentry.io":              "Sentry",
	"stripe.com":             "Stripe",
	"twilio.com":             "Twilio",
}
