# Vendor prices: egress and small/medium VMs

Read on 2026-12-03. Every number comes from the vendor's own domain, fetched
that day. Nothing here is from memory or a third-party site.

How to read this file:

- The fetch tool returns a model-written extract of each page, not the raw
  HTML. Text in double quotes is what the tool returned as a verbatim quote.
  Table rows returned from a page are marked "row"; they are the tool's
  transcription of a table, not a sentence quote.
- The AWS data-transfer rows are the exception: the raw CSV was saved and
  searched directly, so those are exact.
- "derived" means arithmetic on a quoted number (hourly price x 730 hours, or
  per-TB divided by 1000). Derived values are not vendor-published.
- "not established" means the vendor page did not yield the number; the row
  says what was tried.
- All prices are USD unless the row says EUR. Tax is excluded where the page
  says so; where the page is silent the row says "tax not stated".

## Hetzner Cloud

Currency EUR, excluding VAT. The page has a USD option that was not read.

| item | value | unit | scope/notes | URL | quote |
|---|---|---|---|---|---|
| Egress overage, EU | 1.00 | EUR per TB (derived: 0.001 EUR/GB) | excl. VAT. The page text says "per hour" after the amount, which reads like a label artifact; the docs page below gives a plain per-TB rate | https://www.hetzner.com/cloud/regular-performance | "For each additional TB at EU-Central locations we charge € 1.00 per hour, excl. VAT." |
| Egress overage, US | 1.00 | EUR per TB (derived: 0.001 EUR/GB) | excl. VAT, same "per hour" caveat | https://www.hetzner.com/cloud/regular-performance | "For each additional TB at U.S. locations we charge € 1.00 per hour, excl. VAT." |
| Egress overage, Asia-Pacific | 7.40 | EUR per TB | excl. VAT, same caveat | https://www.hetzner.com/cloud/regular-performance | "For each additional TB at AP locations we charge € 7.40 per hour, excl. VAT." |
| Egress overage, docs wording | 1 (1.20 USD) | EUR per TB | Sits in the general traffic section of a page that also covers dedicated servers; the page does not say outright that it applies to cloud servers. Billed in 100 MB blocks | https://docs.hetzner.com/robot/general/traffic/ | "We will charge € 1 ($1.20)/TB for overusage." |
| Included traffic, EU | 20 | TB per month | Per server | https://www.hetzner.com/cloud/cost-optimized | "Cloud servers located in the EU include at least 20 TB of included traffic." |
| Included traffic, US | at least 1 (1-5 for CPX by plan) | TB per month | Per server | https://www.hetzner.com/cloud/regular-performance ; https://docs.hetzner.com/robot/general/traffic/ | "Cloud servers located in the U.S. include at least 1 TB of included traffic." ; "1-5 TB for US locations, depending on plan" |
| What is billed | outgoing only | - | Incoming and internal traffic free; traffic to another network zone over public IPs counts as outgoing | https://docs.hetzner.com/cloud/billing/faq/ | "We only bill for outgoing traffic. Incoming and internal traffic is free." |
| Pooling of included traffic | not established | - | The billing FAQ gives a per-server example only ("Your server has 20TB included traffic."); no sentence on pooling across servers or the account | https://docs.hetzner.com/cloud/billing/faq/ | "Your server has 20TB included traffic." |
| Small VM: CX23 (EU: NBG1, HEL1) | 5.99 | EUR per month | 2 vCPU, 4 GB, 40 GB NVMe, 20 TB traffic, hourly 0.0096 EUR, excl. VAT. Shared Intel/AMD. Page marked every plan "currently unavailable" on the fetch | https://www.hetzner.com/cloud/cost-optimized | row: CX23, 2, 4 GB, 40 GB NVMe, 20 TB, € 5.99, € 0.0096 |
| Medium VM: CX33 (EU: NBG1, HEL1) | 8.99 | EUR per month | 4 vCPU, 8 GB, 80 GB NVMe, 20 TB traffic, hourly 0.0144 EUR, excl. VAT | https://www.hetzner.com/cloud/cost-optimized | row: CX33, 4, 8 GB, 80 GB NVMe, 20 TB, € 8.99, € 0.0144 |
| Small VM alt: CPX22 (EU) | 19.99 (NBG1), 16.99 (HEL1) | EUR per month | 2 vCPU, 4 GB, 80 GB NVMe, 20 TB, hourly 0.0272 EUR, excl. VAT | https://www.hetzner.com/cloud/regular-performance | row: CPX22, 2, 4 GB, 80 GB NVMe, NBG1, 20 TB, € 19.99, € 0.0272 |
| Medium VM alt: CPX32 (EU) | 35.99 (NBG1), 30.49 (HEL1) | EUR per month | 4 vCPU, 8 GB, 160 GB NVMe, 20 TB, hourly 0.0489 EUR, excl. VAT | https://www.hetzner.com/cloud/regular-performance | row: CPX32, 4, 8 GB, 160 GB NVMe, NBG1, 20 TB, € 35.99, € 0.0489 |
| US VM: CPX21 (HIL, ASH) | 32.49 | EUR per month | 3 vCPU, 4 GB, 80 GB NVMe, 2 TB traffic, hourly 0.0521 EUR, excl. VAT. No 2 vCPU / 4 GB US row was returned | https://www.hetzner.com/cloud/regular-performance | row: CPX21, 3, 4 GB, 80 GB NVMe, ASH, 2 TB, € 32.49, € 0.0521 |
| US VM: CPX31 (HIL, ASH) | 62.99 | EUR per month | 4 vCPU, 8 GB, 160 GB NVMe, 3 TB traffic, hourly 0.1009 EUR, excl. VAT | https://www.hetzner.com/cloud/regular-performance | row: CPX31, 4, 8 GB, 160 GB NVMe, ASH, 3 TB, € 62.99, € 0.1009 |

Caveat: the Hetzner plan rows came back with every "Create" button reading
"This product is currently unavailable. Please check back later." That may be
a rendering state of the fetched page. The US CPX prices are much higher than
the EU ones in the same table; check them in a browser before relying on them.

## DigitalOcean

Currency shown as "$" only; the page does not name the currency or a region.
Tax: "We're required by law to apply taxes in some countries."

| item | value | unit | scope/notes | URL | quote |
|---|---|---|---|---|---|
| Egress overage | 0.01 | USD per GiB | Outbound from Droplets beyond the pooled allowance | https://docs.digitalocean.com/platform/billing/bandwidth/ | "Additional outbound transfer is billed at $0.01 per GiB." |
| Included allowance | per plan (see VM rows) | GiB per month | Each Droplet adds its plan's allowance to one pool for the whole team | https://docs.digitalocean.com/platform/billing/bandwidth/ | "Transfer allowance and usage is pooled cumulatively across all Droplets at the team level, not individually per Droplet." |
| Inbound | free | - | - | https://docs.digitalocean.com/platform/billing/bandwidth/ | "Inbound transfer to Droplets is free." |
| Private (VPC) traffic | separate interface | - | The fetched quote does not itself say VPC traffic is free; not established beyond this sentence | https://docs.digitalocean.com/platform/billing/bandwidth/ | "Data transfer between Droplets over the VPC network uses a private network interface." |
| Small VM: Basic 4 GiB / 2 vCPU | 24.00 | USD per month | 80 GiB SSD, 4,000 GiB transfer, 0.03571 USD/hour. The page has Regular / Premium Intel / Premium AMD tabs and the fetch did not show which tab the row is from | https://www.digitalocean.com/pricing/droplets | row: 4 GiB, 2 vCPUs, 4,000 GiB, 80 GiB, $0.03571, $24.00 |
| Medium VM: Basic 8 GiB / 4 vCPU | 48.00 | USD per month | 160 GiB SSD, 5,000 GiB transfer, 0.07143 USD/hour. Same tab caveat | https://www.digitalocean.com/pricing/droplets | row: 8 GiB, 4 vCPUs, 5,000 GiB, 160 GiB, $0.07143, $48.00 |
| Extra row: Basic 2 GiB / 2 vCPU | 18.00 | USD per month | 60 GiB SSD, 3,000 GiB transfer | https://www.digitalocean.com/pricing/droplets | row: 2 GiB, 2 vCPUs, 3,000 GiB, 60 GiB, $0.02679, $18.00 |
| Monthly cap | flat monthly price | - | Bundled plans cap at the monthly price | https://www.digitalocean.com/pricing/droplets | "Bundled Plans have a monthly cap, so you'll never pay more than the flat monthly price for that plan." |

## AWS EC2

USD, US East (N. Virginia). Tax not stated on the pages read.

The egress rows are exact lines from AWS's price-list CSV (publication date
in the file: 2026-11-19T10:58:41Z, effective date 2026-11-01), filtered to
From "US East (N. Virginia)", To "External", transfer type "AWS Outbound".

| item | value | unit | scope/notes | URL | quote |
|---|---|---|---|---|---|
| Egress to internet, first 10 TB/month | 0.09 | USD per GB | Range 0-10240 GB, after the free tier | https://pricing.us-east-1.amazonaws.com/offers/v1.0/aws/AWSDataTransfer/current/us-east-1/index.csv | "$0.090 per GB - first 10 TB / month data transfer out beyond the global free tier" |
| Egress to internet, next 40 TB | 0.085 | USD per GB | Range 10240-51200 GB | same CSV | "$0.085 per GB - next 40 TB / month data transfer out" |
| Egress to internet, next 100 TB | 0.07 | USD per GB | Range 51200-153600 GB | same CSV | "$0.070 per GB - next 100 TB / month data transfer out" |
| Egress to internet, over 150 TB | 0.05 | USD per GB | Range 153600 GB and up | same CSV | "$0.050 per GB - greater than 150 TB / month data transfer out" |
| Free allowance | 100 | GB per month | Per AWS customer, aggregated across all AWS services and Regions except China and GovCloud. The tool returned the sentence in two pieces | https://aws.amazon.com/ec2/pricing/on-demand/ | "AWS customers receive 100 GB of free data transfer out to the internet free each month, aggregated across" ... "all AWS Services and Regions (except China and GovCloud)." |
| Tier aggregation | account-wide across services | - | Tiers count combined outbound usage of EC2, S3 and other services | https://aws.amazon.com/ec2/pricing/on-demand/ | "Rate tiers take into account your aggregate usage for Data Transfer Out to the Internet across Amazon EC2, Amazon S3, Amazon Glacier," |
| Small VM: t3.medium | 0.0418 per hour (derived: 30.51 per month at 730 h) | USD | 2 vCPU, 4.0 GiB, Linux on-demand, burstable (20% baseline per vCPU) | https://aws.amazon.com/ec2/instance-types/t3/ | row: "t3.medium, 2, 4.0, 20%, 24, 5, Up to 2,085, $0.0418, $0.025, $0.017" ; "Prices shown are for Linux/Unix in US East (Northern Virginia) AWS Region." |
| Medium VM: t3.xlarge | 0.1670 per hour (derived: 121.91 per month at 730 h) | USD | 4 vCPU, 16.0 GiB. AWS has no 4 vCPU / 8 GiB size in the t3 family; this is the 4 vCPU one | https://aws.amazon.com/ec2/instance-types/t3/ | row: "t3.xlarge, 4, 16.0, 40%, 96, 5, Up to 2,780, $0.1670, $0.099, $0.067" |
| Extra: t3.large | 0.0835 per hour (derived: 60.96 per month at 730 h) | USD | 2 vCPU, 8.0 GiB | https://aws.amazon.com/ec2/instance-types/t3/ | row: t3.large, 2, 8.0, 30%, 36, 5, Up to 2,780, $0.0835 |
| t4g.medium / t4g.xlarge specs | 2 vCPU / 4 GiB ; 4 vCPU / 16 GiB | - | Specs only | https://aws.amazon.com/ec2/instance-types/t4/ | row: "t4g.medium, 2, 4, 20%, 24, Up to 5, Up to 2,085" ; "t4g.xlarge, 4, 16, 40%, 96, Up to 5, Up to 2,780" |
| t4g prices | not established | - | The t4 page has no price column; https://aws.amazon.com/ec2/instance-types/t4g/ returned 404; the on-demand page renders its price table with JavaScript and returned no rows | https://aws.amazon.com/ec2/instance-types/t4/ | - |
| A 4 vCPU / 8 GiB instance (c-class) and any m-class price | not established | - | Not fetched; the on-demand page returned no instance rows | https://aws.amazon.com/ec2/pricing/on-demand/ | - |

Tried and failed for AWS:
https://b0.p.awsstatic.com/pricing/2.0/meteredUnitMaps/datatransfer/USD/current/datatransfer.json
exceeded the fetch tool's 10 MB limit.

## Azure

USD, region `eastus`, Linux pay-as-you-go ("Consumption"), from the official
Retail Prices API and the bandwidth pricing page. Tax not stated.

| item | value | unit | scope/notes | URL | quote |
|---|---|---|---|---|---|
| Egress, Microsoft premium global network, next 10 TB | 0.087 | USD per GB | From North America or Europe to any destination, after the first 100 GB | https://azure.microsoft.com/en-us/pricing/details/bandwidth/ | "From North America, Europe to any destination, Free, $0.087 per GB, $0.083 per GB, $0.07 per GB, $0.05 per GB" (columns: "First 100 GB/Month, Next 10 TB/Month, Next 40 TB/Month, Next 100 TB/Month, Next 350 TB/Month") |
| Egress, premium network, later tiers | 0.083 / 0.07 / 0.05 | USD per GB | Next 40 TB / next 100 TB / next 350 TB | same page | same row |
| Egress, routing preference Internet (transit ISP), next 10 TB | 0.08 | USD per GB | Cheaper routing option; later tiers 0.065 / 0.06 / 0.04 | https://azure.microsoft.com/en-us/pricing/details/bandwidth/ | "From North America, Europe to any destination, Free, $0.08 per GB, $0.065 per GB, $0.06 per GB, $0.04 per GB" |
| Egress, API cross-check (eastus) | 0.087 from 100 GB; 0.083 from 10335; 0.07 from 51295; 0.05 from 153695 | USD per 1 GB | productName "Rtn Preference: MGN", meterName "Standard Data Transfer Out", tierMinimumUnits as listed | https://prices.azure.com/api/retail/prices?$filter=serviceName eq 'Bandwidth' and armRegionName eq 'eastus' and priceType eq 'Consumption' | row: Rtn Preference: MGN, Standard Data Transfer Out, 100.0, 0.087, 1 GB, USD, eastus |
| Egress, API cross-check, routing preference Internet (eastus) | 0.08 from 100 GB; 0.065 from 10100; 0.06 from 50100; 0.04 from 150100 | USD per 1 GB | productName "Bandwidth - Routing Preference: Internet" | same API URL | row: Bandwidth - Routing Preference: Internet, Standard Data Transfer Out, 100.0, 0.08, 1 GB, USD, eastus |
| Free allowance | 100 | GB per month | "to all customers ... in all Azure regions". The page does not say whether the 100 GB is counted per subscription, per account or per region | https://azure.microsoft.com/en-us/pricing/details/bandwidth/ | "Azure already offers the first 100 GB/month of egressed data for free to all customers" ... "in all Azure regions around the world (see Internet Egress table above)." |
| Inbound | 0.0 | USD per GB | meterName "Standard Data Transfer In" | same API URL | row: Rtn Preference: MGN, Standard Data Transfer In, 0.0, 0.0, 1 GB, USD, eastus |
| Small VM: Standard_B2s | 0.0416 per hour (derived: 30.37 per month at 730 h) | USD | 2 vCPU, 4 GiB, burstable. Microsoft marks the Bv1 series "End of Life" with an announced retirement | https://prices.azure.com/api/retail/prices?$filter=serviceName eq 'Virtual Machines' and armRegionName eq 'eastus' and priceType eq 'Consumption' and (armSkuName eq 'Standard_B2s' or ...) ; https://learn.microsoft.com/en-us/azure/virtual-machines/sizes/general-purpose/bv1-series | row: Standard_B2s, Virtual Machines BS Series, B2s, 0.0416, 1 Hour, USD, eastus ; row: "Standard_B2s, 2, 4" |
| Small VM alt: Standard_F2s_v2 | 0.0846 per hour (derived: 61.76 per month) | USD | 2 vCPU, 4 GiB, not burstable | https://prices.azure.com/api/retail/prices?$filter=serviceName eq 'Virtual Machines' and armRegionName eq 'eastus' and priceType eq 'Consumption' and (armSkuName eq 'Standard_F4s_v2' or armSkuName eq 'Standard_F2s_v2' or armSkuName eq 'Standard_B2ms') ; https://learn.microsoft.com/en-us/azure/virtual-machines/sizes/compute-optimized/fsv2-series | row: Standard_F2s_v2, Virtual Machines FSv2 Series, F2s v2, 0.0846, 1 Hour, USD ; row: "Standard_F2s_v2, 2, 4" |
| Medium VM: Standard_F4s_v2 | 0.169 per hour (derived: 123.37 per month) | USD | 4 vCPU, 8 GiB. The only 4 vCPU / 8 GiB size read; it is F-series, not B or D | same two URLs as the row above | row: Standard_F4s_v2, Virtual Machines FSv2 Series, F4s v2, 0.169, 1 Hour, USD ; row: "Standard_F4s_v2, 4, 8" |
| Medium VM alt: Standard_B4ms | 0.166 per hour (derived: 121.18 per month) | USD | 4 vCPU, 16 GiB, burstable, Bv1 (End of Life) | first VM API URL ; bv1-series page | row: Standard_B4ms, Virtual Machines BS Series, B4ms, 0.166, 1 Hour, USD ; row: "Standard_B4ms, 4, 16" |
| Extra: Standard_D2s_v5 / Standard_D4s_v5 | 0.096 / 0.192 per hour (derived: 70.08 / 140.16 per month) | USD | vCPU and RAM for Dsv5 not established here (size page not fetched) | first VM API URL | row: Standard_D2s_v5, Virtual Machines Dsv5 Series, D2s v5, 0.096 ; Standard_D4s_v5, D4s v5, 0.192 |
| Extra: Standard_B2s_v2 / Standard_B4s_v2 | 0.0832 / 0.166 per hour | USD | vCPU and RAM for Bsv2 not established here | first VM API URL | row: Standard_B2s_v2, Virtual Machines Bsv2 Series, B2s v2, 0.0832 ; Standard_B4s_v2, B4s v2, 0.166 |

## Google Cloud

The three Google pricing pages could not be read. Each returned only its
title and "[Content truncated due to length...]" (71 characters of text):
https://cloud.google.com/vpc/network-pricing (also with `?hl=en`),
https://cloud.google.com/network-tiers/pricing,
https://cloud.google.com/vpc/pricing,
https://cloud.google.com/compute/vm-instance-pricing,
https://cloud.google.com/compute/all-pricing.
https://cloud.google.com/products/compute/pricing/general-purpose exceeded the
10 MB limit. https://cloudbilling.googleapis.com/v1/services/6F81-5844-456A/skus
returned 403 (needs an API key).

| item | value | unit | scope/notes | URL | quote |
|---|---|---|---|---|---|
| Egress, Premium Tier | not established | USD per GiB | Pages unreadable (above). A web search snippet attributed to cloud.google.com/vpc/network-pricing said about 0.12 per GiB for 1-1,024 GiB; that is a search summary, not a fetched quote, so it is unverified | https://cloud.google.com/vpc/network-pricing | - |
| Egress, Standard Tier | not established | USD per GiB | A web search snippet attributed to cloud.google.com/network-tiers/pricing said 0.085 per GiB for 200-10,240 GiB and 0.065 for 10,240-153,600 GiB; unverified for the same reason | https://cloud.google.com/network-tiers/pricing | - |
| Free allowance, Standard Tier | 200 | GB per month | Per region, across all of the customer's projects, per SKU. Tool returned the sentence in two pieces | https://docs.cloud.google.com/network-tiers/docs/overview | "Standard Tier includes a Free Tier, providing 200 GB of free Standard Tier" ... "usage per month in each region that you use across all of your projects, on a per SKU basis." |
| Free allowance, Premium Tier | not established | - | Pricing page unreadable | https://cloud.google.com/vpc/network-pricing | - |
| Tier price relation | Standard cheaper than Premium | - | No numbers on this page | https://docs.cloud.google.com/network-tiers/docs/overview | "Standard Tier is priced lower than Premium Tier for $/GB." |
| Small VM: e2-medium specs | 2 vCPU (shared-core, 1 fractional), 4 GB | - | Specs only | https://docs.cloud.google.com/compute/docs/general-purpose-machines | row: "e2-medium, 2, 1, 4, No, 16, 3, Up to 2" |
| e2-standard-2 specs | 2 vCPU, 8 GB | - | Specs only | same docs page | row: "e2-standard-2, 2, 8, No, 128, 257, Up to 4" |
| Medium VM: e2-standard-4 specs | 4 vCPU, 16 GB | - | Specs only. e2-highcpu-4 is 4 vCPU / 4 GB; no predefined E2 type with 4 vCPU / 8 GB was in the rows read | same docs page | row: "e2-standard-4, 4, 16, No, 128, 257, Up to 8" ; "e2-highcpu-4, 4, 4, No, 128, 257, Up to 8" |
| E2 instance prices | not established | USD | Pricing pages unreadable. A web search snippet said e2-standard-2 in us-central1 is "$0.06701142 / 1 hour"; unverified (search summary, page not fetched) | https://cloud.google.com/compute/vm-instance-pricing | - |

## Fly.io

USD. Tax not stated. Machine prices are for the `iad` and `ewr` regions.

| item | value | unit | scope/notes | URL | quote |
|---|---|---|---|---|---|
| Egress, North America and Europe | 0.02 | USD per GB | Outbound to the internet | https://docs.fly.io/about/pricing | "$0.02/GB in North America and Europe" |
| Egress, Asia Pacific, Oceania, South America | 0.04 | USD per GB | - | https://docs.fly.io/about/pricing | "$0.04/GB in Asia Pacific, Oceania, and South America" |
| Egress, Africa and India | 0.12 | USD per GB | - | https://docs.fly.io/about/pricing | "$0.12/GB in Africa and India" |
| Private transfer between regions | 0.006 | USD per GB | North America and Europe; 0.015 and 0.050 in the other two groups | https://docs.fly.io/about/pricing | "$0.006/GB in North America and Europe" |
| Included egress allowance | none stated | - | No free outbound GB allowance appeared on the page. The tool reported, without a verbatim quote, that personal organizations on the Free plan get 5 USD of usage a month that can cover data transfer; treat that as unverified | https://docs.fly.io/about/pricing | "Inbound data is free" ; "Data transfer within a region is free." |
| Machine: shared-cpu-2x, 2 GB | 13.39 | USD per month | Started Machine, shared CPU | https://docs.fly.io/about/pricing | "Started Machine, `shared-cpu-2x` with 2GB RAM" ... "$13.39/month" |
| Additional RAM | 6.00 | USD per GB per month | - | https://docs.fly.io/about/pricing | "$6.00/GB/month" ; "RAM added beyond the amount included with the CPU preset." |
| Small VM: shared-cpu-2x with 4 GB | not established (derived estimate 25.39) | USD per month | Not listed. 13.39 + 2 x 6.00 is arithmetic on the two rows above, not a published price | https://docs.fly.io/about/pricing | - |
| Small VM alt: performance-2x, 4 GB | 66.00 | USD per month | 2 dedicated CPUs, 4 GB | https://docs.fly.io/about/pricing | "Started Machine, `performance-2x` with 4GB RAM" ... "$66.00/month" |
| Medium VM: shared-cpu-4x 8 GB, performance-4x 8 GB | not established | - | The preset table on the page did not render in the fetch; no rows for these presets | https://docs.fly.io/about/pricing | - |
| Region for Machine prices | iad, ewr | - | - | https://docs.fly.io/about/pricing | "Machine prices in this table are for Ashburn, Virginia (`iad`) and Secaucus, NJ (`ewr`), our lowest-priced regions." |

https://fly.io/docs/about/pricing/ redirects (301) to https://docs.fly.io/about/pricing.

## OVHcloud

VPS prices shown with "$" on both the World site and the US site; the page
does not name the currency code, state tax, or state the commitment behind
the "From" price.

| item | value | unit | scope/notes | URL | quote |
|---|---|---|---|---|---|
| Egress price, VPS | 0 (traffic unlimited, speed-capped) | - | No per-GB charge appears; traffic is "unlimited" up to the plan's port speed | https://www.ovhcloud.com/en/vps/ | "Unlimited traffic" ; "Unlimited bandwidth, up to 3 Gbps*" |
| Egress exception, Asia-Pacific VPS | 1 TB quota (VPS-1, VPS-2), then throttled to 10 Mbps | TB per month, per VPS | Mumbai, Singapore, Sydney. The tool reported 3 TB for VPS-3 and VPS-4 without a verbatim quote | https://us.ovhcloud.com/vps/ | "VPSs in Asia-Pacific (Mumbai, Singapore, Sydney) have a monthly traffic quota: 1 TB for VPS-1 and VPS-2," ... "Beyond that, bandwidth is limited to 10 Mbps." |
| Small VM: VPS-1 | from 4.54 | "$" per month | 2 vCores, 4 GB, 40 GB SSD NVMe, 500 Mbps public port. "From" price; commitment term and tax not stated | https://www.ovhcloud.com/en/vps/ | "From $4.54 /month" |
| Medium VM: VPS-2 | from 8.50 | "$" per month | 4 vCores, 8 GB, 75 GB SSD NVMe, 1 Gbps public port | https://www.ovhcloud.com/en/vps/ | "From $8.50 /month" |
| Extra: VPS-3 / VPS-4 | from 12.32 / from 23.37 | "$" per month | 6 vCores, 12 GB, 100 GB, 2 Gbps / 8 vCores, 24 GB, 200 GB, 3 Gbps | https://www.ovhcloud.com/en/vps/ | "From $12.32 /month" ; "From $23.37 /month" |
| US site VPS prices | same four figures | "$" per month | The US page returned the same four prices; its banner says "up to 1.5 Gbps" | https://us.ovhcloud.com/vps/ | "Unlimited bandwidth, up to 1.5 Gbps*" |
| Public Cloud instance prices (b3, c3, d2) | not established | - | The page text is 78,407 characters and every window read (offsets 0, 30000, 55000) held navigation only, then "[Content truncated due to length...]" | https://www.ovhcloud.com/en/public-cloud/prices/ | - |
| Public Cloud egress price or inclusion | not established | - | Same page; only the menu label "Instance Public Traffic" appeared | https://www.ovhcloud.com/en/public-cloud/prices/ | - |

## Vultr

The plans API response does not name a currency; the docs and blog use "$".
Tax not stated. https://www.vultr.com/pricing/ and
https://www.vultr.com/resources/faq/?query=bandwidth both returned 403.

| item | value | unit | scope/notes | URL | quote |
|---|---|---|---|---|---|
| Egress overage | 0.01 | USD per GB | Beyond the quota | https://docs.vultr.com/support/platform/billing/what-is-the-bandwidth-overage-rate | "Bandwidth usage exceeding your plan's allocated quota is billed at an overage rate of $0.01 per GB." |
| Free allowance | 2 | TB per month | Per customer, on top of each instance's included transfer. Source is a vendor blog post dated November 30, 2022; no current docs page confirming it was readable | https://blogs.vultr.com/Vultr-Announces-Reduced-Bandwidth-Pricing-2-Tb-Of-Free-Monthly-Egress-Free-Ingress-And-Global-Pooling | "Every Vultr customer will now receive two terabytes (2 TB) of free outbound data transfer every month." |
| Pooling | account-level, all instances and locations | - | Same 2022 blog post | same blog URL | "All customers will receive global account-level pooling of transfer across all instances and locations." |
| Inbound | free | - | Same 2022 blog post | same blog URL | "Data ingress will now be free." |
| Small VM: vc2-2c-4gb | 20 | per month (currency not named in the API) | 2 vCPU, 4096 MB, 80 GB disk, bandwidth 3072 (GB), hourly 0.027. Regular cloud compute; listed in ewr, ord, dfw among others | https://api.vultr.com/v2/plans?type=vc2&per_page=100 | row: id vc2-2c-4gb, vcpu_count 2, ram 4096, disk 80, bandwidth 3072, monthly_cost 20, hourly_cost 0.027 |
| Medium VM: vc2-4c-8gb | 40 | per month (currency not named in the API) | 4 vCPU, 8192 MB, 160 GB disk, bandwidth 4096 (GB), hourly 0.055 | https://api.vultr.com/v2/plans?type=vc2&per_page=100 | row: id vc2-4c-8gb, vcpu_count 4, ram 8192, disk 160, bandwidth 4096, monthly_cost 40, hourly_cost 0.055 |
| High-performance plan prices | not established | - | Not fetched; the pricing page returned 403 | https://www.vultr.com/pricing/ | - |

https://docs.vultr.com/support/platform/billing/how-does-vultr-bandwidth-billing-work
and https://docs.vultr.com/platform/billing/bandwidth returned 404.

## Cloudflare (comparison only)

USD. Cloudflare is not a VM host; these rows say what it charges for bytes.

| item | value | unit | scope/notes | URL | quote |
|---|---|---|---|---|---|
| Free plan | 0 | USD per month | - | https://www.cloudflare.com/plans/network-cdn/ | "$0" |
| Pro plan | 20 (annual) / 25 (monthly) | USD per month | - | https://www.cloudflare.com/plans/network-cdn/ | "/mo billed annually, or USD 25/mo billed monthly" |
| Proxied traffic (CDN) bandwidth on Free/Pro | no per-GB price listed | - | The plans page lists CDN as "Included" on all plans and names no bandwidth price or limit. No sentence saying "no bandwidth charges" was found, so "free and unlimited" is not established as a quote | https://www.cloudflare.com/plans/network-cdn/ | "Unmetered DDoS Protection" (refers to DDoS protection, not bandwidth) |
| Proxied traffic: content restriction | video and large files need a paid service | - | Applies to non-Enterprise customers; this is the real limit on heavy bytes through the proxy. Tool returned the sentence in pieces | https://www.cloudflare.com/service-specific-terms-application-services/ | "Unless you are an Enterprise customer, Cloudflare offers specific Paid Services" ... "that you must use in order to serve video and other large files via the CDN." ; "if you use or are suspected of using the CDN without such Paid Services to serve video" ... "or a disproportionate percentage of pictures, audio files, or other large files." |
| Cloudflare Tunnel price | not established | - | No price or "free" sentence on the three pages read. The Zero Trust plans page said only "Start a proof of concept with our free plan today." | https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/ ; https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/ ; https://www.cloudflare.com/plans/zero-trust-services/ | - |
| Cloudflare Tunnel bandwidth charge | no per-GB price found | - | The Tunnel FAQ applies the same large-file term to public hostname routes on Free, Pro and Business; private network routes are not subject to it (tool paraphrase, only the fragment is quoted) | https://developers.cloudflare.com/cloudflare-one/faq/cloudflare-tunnels-faq/ | "require you to use a specific paid service to serve video and other large files." |
| Spectrum overage | 1 | USD per GB | For SSH, Minecraft and RDP apps on self-serve plans | https://www.cloudflare.com/application-services/products/cloudflare-spectrum/rdp/ | "5GB monthly data allowance $1/GB overage fees" |
| Spectrum included data | 5 GB and 10 GB | GB per month | The page lists 5 GB then 10 GB for SSH and Minecraft, and 10 GB for RDP, under columns Pro, Business, Enterprise. Mapping 5 GB to Pro and 10 GB to Business is read from column order; it fits the docs table, where RDP is "No" on Pro and "Yes" on Business | https://www.cloudflare.com/application-services/products/cloudflare-spectrum/rdp/ ; https://developers.cloudflare.com/spectrum/protocols-per-plan/ | "10GB monthly data allowance $1/GB overage fees" ; row: "RDP (one app allowed), No, Yes, Yes" |
| Spectrum availability | paid add-on on Pro and Business; arbitrary TCP/UDP is Enterprise only | - | Enterprise per-GB price not published | https://developers.cloudflare.com/spectrum/ ; https://developers.cloudflare.com/spectrum/protocols-per-plan/ | "Custom TCP/UDP applications require an Enterprise plan with Spectrum as a paid add-on." |
| Whether Spectrum counts ingress, egress or both | not established | - | No page read says how the GB are counted | - | - |
| Workers egress | 0 | USD per GB | - | https://developers.cloudflare.com/workers/platform/pricing/ | "There are no additional charges for data transfer (egress) or throughput (bandwidth)." |
| Workers Paid minimum | 5 | USD per month per account | - | https://developers.cloudflare.com/workers/platform/pricing/ | "minimum charge of $5 USD per month for an account." |
| Durable Objects egress | no egress line item | - | The page bills compute and storage only and never mentions egress or bandwidth | https://developers.cloudflare.com/durable-objects/platform/pricing/ | "Durable Objects can incur two types of billing: compute and storage." ; "There is no charge for outgoing WebSocket messages, nor for incoming WebSocket protocol pings." |
| Other Cloudflare egress prices seen | Containers: 0.025 per GB after 1 TB (NA/EU); TURN/SFU: 0.05 per GB after 1,000 GB | USD per GB | Reported by the tool from the plans page, not as full verbatim sentences; unverified | https://www.cloudflare.com/plans/ | "Network Egress (NA/EU)" |

https://developers.cloudflare.com/support/account-management-billing/billing-cloudflare-add-on-services/billing-for-spectrum/
redirects (301) to https://www.cloudflare.com/plans/, which has no Spectrum
per-GB text.

## Not established

- Hetzner: whether included traffic pools across servers; why the overage
  sentence says "per hour"; a 2 vCPU / 4 GB plan in a US location; USD prices.
- DigitalOcean: which CPU tab (Regular or Premium) the 24 and 48 USD rows
  belong to; a sentence saying VPC traffic is free.
- AWS: t4g prices; any m-class or 4 vCPU / 8 GiB instance price.
- Azure: scope of the free 100 GB (subscription, account or region); vCPU and
  RAM of the Dsv5 and Bsv2 sizes.
- Google Cloud: every egress price (Premium and Standard), the Premium free
  allowance, and every E2 instance price.
- Fly.io: published prices for shared-cpu-2x 4 GB, shared-cpu-4x 8 GB and
  performance-4x 8 GB; any free egress allowance.
- OVHcloud: Public Cloud instance prices and egress terms; currency code, tax
  and commitment behind the VPS "From" prices.
- Vultr: a current (post-2022) page confirming the 2 TB free allowance and
  pooling; currency of the API prices; high-performance plan prices.
- Cloudflare: Tunnel price; an explicit "no bandwidth charge" sentence for
  proxied traffic; how Spectrum counts GB; Enterprise Spectrum rate.
