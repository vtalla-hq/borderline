package geo

import (
	"net"
	"testing"
)

func prefixNet(t *testing.T, cidr string) *net.IPNet {
	t.Helper()
	_, n, err := net.ParseCIDR(cidr)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestHostnamesThatNameARegion(t *testing.T) {
	for host, want := range map[string]string{
		// AWS
		"logs.ca-central-1.amazonaws.com":                 "ca-central-1",
		"s3.dualstack.ca-central-1.amazonaws.com":         "ca-central-1",
		"bucket.s3.us-west-2.amazonaws.com":               "us-west-2",
		"bucket.s3-us-west-2.amazonaws.com":               "us-west-2",
		"bucket.s3-website-eu-west-1.amazonaws.com":       "eu-west-1",
		"bucket.s3-website.eu-central-1.amazonaws.com":    "eu-central-1",
		"abc123.execute-api.us-east-1.amazonaws.com":      "us-east-1",
		"lb-1234.us-east-2.elb.amazonaws.com":             "us-east-2",
		"db.c1abc.ca-west-1.rds.amazonaws.com":            "ca-west-1",
		"ec2-203-0-113-5.eu-west-3.compute.amazonaws.com": "eu-west-3",
		"ec2-203-0-113-5.compute-1.amazonaws.com":         "us-east-1",
		"s3.cn-north-1.amazonaws.com.cn":                  "cn-north-1",
		"abc.lambda-url.ca-central-1.on.aws":              "ca-central-1",
		"env.ca-central-1.elasticbeanstalk.com":           "ca-central-1",
		"ca-central-1.s3.us-east-1.amazonaws.com":         "us-east-1", // the bucket's name is not the region
		"us-east-1.ca-central-1.elb.amazonaws.com":        "ca-central-1",
		// Azure
		"vm.canadacentral.cloudapp.azure.com":               "canadacentral",
		"app-abc123.canadaeast-01.azurewebsites.net":        "canadaeast",
		"app.wittyriver-1a2b.eastus2.azurecontainerapps.io": "eastus2",
		"app-abc123.eastus2-01.azurewebsites.net":           "eastus2",
		"canadacentral-1.in.applicationinsights.azure.com":  "canadacentral",
		"westeurope.api.cognitive.microsoft.com":            "westeurope",
		// Google Cloud
		"us-central1-aiplatform.googleapis.com":                 "us-central1",
		"europe-west1-aiplatform.googleapis.com":                "europe-west1",
		"storage.northamerica-northeast1.rep.googleapis.com":    "northamerica-northeast1",
		"northamerica-northeast2-my-project.cloudfunctions.net": "northamerica-northeast2",
		"europe-west12-docker.pkg.dev":                          "europe-west12",
		"service-1234567890.us-east4.run.app":                   "us-east4",
		// Others
		"namespace.compat.objectstorage.ca-montreal-1.oraclecloud.com": "ca-montreal-1",
		"bucket.tor1.digitaloceanspaces.com":                           "tor1",
		"tor1.digitaloceanspaces.com":                                  "tor1",
		// A region code on the vendor's own domain
		"logs.us-east-1.vendor.example":        "us-east-1",
		"intake.ca-central-1.aws.vendor.co.uk": "ca-central-1",
		"api.canadacentral.vendor.com":         "canadacentral",
		"LOGS.US-East-1.Vendor.Example.":       "us-east-1",
	} {
		got, ok := fromHost(normalise(host))
		if !ok || got.code != want {
			t.Errorf("%s: got %q, want %q", host, got.code, want)
		}
	}
}

func TestMisleadingHostnames(t *testing.T) {
	for host, why := range map[string]string{
		"ca-central-1.s3.amazonaws.com":             "a bucket called ca-central-1",
		"ca-central-1.s3-accelerate.amazonaws.com":  "the same, on the worldwide endpoint",
		"ca-central-1.amazonaws.com":                "no service in front",
		"logs.ca-central-9.amazonaws.com":           "no such region",
		"iam.amazonaws.com":                         "a worldwide service",
		"canadacentral.blob.core.windows.net":       "a storage account called canadacentral",
		"canadacentral.openai.azure.com":            "a resource called canadacentral",
		"canadaeast.azurewebsites.net":              "an app called canadaeast",
		"x.canadaeast.vault.azure.net":              "not a pattern Azure documents",
		"ca-central-1.elasticbeanstalk.com":         "an environment called ca-central-1",
		"us-central1.storage.googleapis.com":        "a bucket called us-central1",
		"us-central1.appspot.com":                   "a project",
		"service-abc-uc.a.run.app":                  "a short code that is not in the table",
		"us-east1x-aiplatform.googleapis.com":       "not a region",
		"ca-central-1.vendor.com":                   "may be a customer's account",
		"ca-central-1.com":                          "a registered domain",
		"ca-central-1.example.com.":                 "the same with a dot at the end",
		"x.ca-central-1.co.uk":                      "a registered domain under a two-part ending",
		"ca-central-1.github.io":                    "a user's page",
		"www.ca-central-1.github.io":                "a user's page",
		"canada.vendor.com":                         "a word, not a region",
		"api.quebec.vendor.com":                     "a word, not a region",
		"montreal-bagels.example":                   "a word, not a region",
		"api.ca.vendor.com":                         "Canada, California or a certificate authority",
		"vendor.ca":                                 "a country ending says nothing about servers",
		"api.us.vendor.com":                         "too short to be sure",
		"api.eu.vendor.com":                         "too short to be sure",
		"files.tor1.vendor.com":                     "DigitalOcean's code on another domain",
		"logs-ca-central-1.vendor.com":              "only part of a label",
		"api.not-ca-central-1.vendor.com":           "only part of a label",
		"x.us-east-1.ca-central-1.vendor.com":       "two regions",
		"logs.ca-central-1.amazonaws.com.evil.com":  "someone else's domain that starts like AWS, with more in front",
		"s3.ca-central-1.notamazonaws.com.evil.com": "",
		"localhost":                                 "no domain",
		"":                                          "empty",
		"192.0.2.1":                                 "an address",
		"[2001:db8::1]":                             "an address",
		"..":                                        "not a name",
		".ca-central-1.":                            "not a name",
	} {
		got, ok := fromHost(normalise(host))
		if ok {
			t.Errorf("%s (%s): believed to be in %s", host, why, got.code)
		}
	}
}

func FuzzFromHost(f *testing.F) {
	f.Add("logs.ca-central-1.amazonaws.com")
	f.Add("a.b.eastus2-01.azurewebsites.net")
	f.Fuzz(func(t *testing.T, host string) {
		if m, ok := fromHost(normalise(host)); ok && m.place.country == "" {
			t.Errorf("%q: region without a place", host)
		}
	})
}
