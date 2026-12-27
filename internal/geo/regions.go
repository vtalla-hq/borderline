package geo

import (
	"maps"
	"strings"
)

// place is where a provider says a region is. Province is set for Canada only.
type place struct{ country, province, city string }

const quebec = "Quebec"

// regions reads lines of "COUNTRY code code ...".
func regions(canada map[string]place, abroad string) map[string]place {
	out := maps.Clone(canada)
	for line := range strings.Lines(abroad) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		for _, code := range fields[1:] {
			out[code] = place{country: fields[0]}
		}
	}
	return out
}

var (
	montreal = place{"CA", quebec, "Montreal"}
	toronto  = place{"CA", "Ontario", "Toronto"}
)

// These tables were read from the providers' pages on 2026-12-26. A region that is missing
// here is not confirmed, which is the safe side.
var (
	// https://docs.aws.amazon.com/global-infrastructure/latest/regions/aws-regions.html
	// Montreal: https://aws.amazon.com/blogs/aws/now-open-aws-canada-central-region
	awsRegions = regions(map[string]place{
		"ca-central-1": montreal,
		"ca-west-1":    {"CA", "Alberta", "Calgary"},
	}, `
		US us-east-1 us-east-2 us-west-1 us-west-2 us-gov-east-1 us-gov-west-1
		AE me-central-1
		AU ap-southeast-2 ap-southeast-4
		BH me-south-1
		BR sa-east-1
		CH eu-central-2
		CN cn-north-1 cn-northwest-1
		DE eu-central-1
		ES eu-south-2
		FR eu-west-3
		GB eu-west-2
		HK ap-east-1
		ID ap-southeast-3
		IE eu-west-1
		IL il-central-1
		IN ap-south-1 ap-south-2
		IT eu-south-1
		JP ap-northeast-1 ap-northeast-3
		KR ap-northeast-2
		MX mx-central-1
		MY ap-southeast-5
		NZ ap-southeast-6
		SE eu-north-1
		SG ap-southeast-1
		TH ap-southeast-7
		TW ap-east-2
		ZA af-south-1`)

	// https://learn.microsoft.com/en-us/azure/reliability/regions-list
	azureRegions = regions(map[string]place{
		"canadacentral": toronto,
		"canadaeast":    {"CA", quebec, "Quebec City"},
	}, `
		US centralus eastus eastus2 northcentralus southcentralus westcentralus westus westus2 westus3
		AE uaecentral uaenorth
		AT austriaeast
		AU australiacentral australiacentral2 australiaeast australiasoutheast
		BE belgiumcentral
		BR brazilsouth brazilsoutheast
		CH switzerlandnorth switzerlandwest
		CL chilecentral
		DE germanynorth germanywestcentral
		DK denmarkeast
		ES spaincentral
		FR francecentral francesouth
		GB uksouth ukwest
		HK eastasia
		ID indonesiacentral
		IE northeurope
		IL israelcentral
		IN centralindia indiasouthcentral southindia westindia
		IT italynorth
		JP japaneast japanwest
		KR koreacentral koreasouth
		MX mexicocentral
		MY malaysiawest southeastasia3
		NL westeurope
		NO norwayeast norwaywest
		NZ newzealandnorth
		PL polandcentral
		QA qatarcentral
		SA saudiarabiaeast
		SE swedencentral
		SG southeastasia
		TW taiwannorth
		ZA southafricanorth southafricawest`)

	// https://docs.cloud.google.com/compute/docs/regions-zones
	googleRegions = regions(map[string]place{
		"northamerica-northeast1": montreal,
		"northamerica-northeast2": toronto,
	}, `
		US us-central1 us-east1 us-east4 us-east5 us-south1 us-west1 us-west2 us-west3 us-west4
		AU australia-southeast1 australia-southeast2
		BE europe-west1
		BR southamerica-east1
		CH europe-west6
		CL southamerica-west1
		DE europe-west3 europe-west10
		ES europe-southwest1
		FI europe-north1
		FR europe-west9
		GB europe-west2
		HK asia-east2
		ID asia-southeast2
		IL me-west1
		IN asia-south1 asia-south2
		IT europe-west8 europe-west12
		JP asia-northeast1 asia-northeast2
		KR asia-northeast3
		MX northamerica-south1
		NL europe-west4
		PL europe-central2
		QA me-central1
		SA me-central2
		SE europe-north2
		SG asia-southeast1
		TH asia-southeast3
		TW asia-east1
		ZA africa-south1`)

	// https://docs.oracle.com/en-us/iaas/Content/General/Concepts/regions.htm
	oracleRegions = regions(map[string]place{
		"ca-montreal-1": montreal,
		"ca-toronto-1":  toronto,
	}, `
		US us-ashburn-1 us-chicago-1 us-phoenix-1 us-sanjose-1
		AE me-abudhabi-1 me-dubai-1
		AU ap-melbourne-1 ap-sydney-1
		BR sa-saopaulo-1 sa-vinhedo-1
		CH eu-zurich-1
		CL sa-santiago-1 sa-valparaiso-1
		CO sa-bogota-1
		DE eu-frankfurt-1
		ES eu-madrid-1 eu-madrid-3
		FR eu-marseille-1 eu-paris-1
		GB uk-cardiff-1 uk-london-1
		ID ap-batam-1
		IL il-jerusalem-1
		IN ap-hyderabad-1 ap-mumbai-1
		IT eu-milan-1 eu-turin-1
		JP ap-osaka-1 ap-tokyo-1
		KR ap-chuncheon-1 ap-seoul-1
		MA af-casablanca-1
		MX mx-monterrey-1 mx-queretaro-1
		MY ap-kulai-2
		NL eu-amsterdam-1
		RS eu-jovanovac-1
		SA me-jeddah-1 me-riyadh-1
		SE eu-stockholm-1
		SG ap-singapore-1 ap-singapore-2
		ZA af-johannesburg-1`)

	// https://docs.digitalocean.com/platform/regional-availability/
	digitalOceanRegions = regions(map[string]place{"tor1": toronto}, `
		US atl1 mkc1 nyc3 ric1 sfo2 sfo3
		AU syd1
		DE fra1
		GB lon1
		IN blr1
		NL ams3
		SG sgp1`)

	// allRegions holds the codes long enough to mean the same on anyone's domain. "tor1" and
	// "nyc3" are not among them.
	allRegions = func() map[string]place {
		out := map[string]place{}
		for _, m := range []map[string]place{awsRegions, azureRegions, googleRegions, oracleRegions} {
			maps.Copy(out, m)
		}
		return out
	}()
)
