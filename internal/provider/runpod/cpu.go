package runpod

import (
	"context"
	"math"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/provider"
)

var _ provider.CPUAPI = (*API)(nil)

func gpuRequest(o provider.Offer, s provider.Spec) map[string]any {
	req := map[string]any{"id": o.Card, "count": 1, "minCudaVersion": s.Want.MinCUDA}
	if s.Want.MinVCPUs > 0 {
		req["minVcpuCountPerGpu"] = s.Want.MinVCPUs
	}
	if s.Want.MinRAMGB > 0 {
		req["minRamPerGpu"] = s.Want.MinRAMGB
	}
	return req
}

type cpuFlavour struct {
	ID          string `json:"id"`
	DataCenters []struct {
		ID           string `json:"id"`
		Availability string `json:"availability"`
	} `json:"dataCenters"`
	Price struct {
		SecurePerVCPU float64 `json:"securePerVcpu"`
	} `json:"price"`
	RAMPerVCPU  float64 `json:"ramGbPerVcpu"`
	DiskPerVCPU float64 `json:"maxContainerDiskGbPerVcpu"`
	VCPU        struct {
		Min int `json:"min"`
		Max int `json:"max"`
	} `json:"vcpu"`
}

// CPUOffers are the allowed flavours that can be rented at w.MinVCPUs vCPUs and hold the disk and memory asked: a
// flavour that cannot is no offer. The price is per vCPU, so an hour costs that times the vCPUs.
func (a *API) CPUOffers(ctx context.Context, w provider.Want) ([]provider.Offer, error) {
	var out struct {
		CPUs []cpuFlavour `json:"cpus"`
	}
	q := url.Values{"include": {"AVAILABILITY"}, "product": {"POD"}, "cloud": {"SECURE"}}
	if _, err := a.c.Do(ctx, http.MethodGet, "/catalog/cpus?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	n := float64(w.MinVCPUs)
	var offers []provider.Offer
	for _, c := range out.CPUs {
		if !slices.Contains(w.Cards, c.ID) || c.Price.SecurePerVCPU <= 0 || w.MinVCPUs < c.VCPU.Min || w.MinVCPUs > c.VCPU.Max ||
			c.DiskPerVCPU*n < float64(w.DiskGB) || c.RAMPerVCPU*n < float64(w.MinRAMGB) {
			continue
		}
		var sites []string
		for _, d := range c.DataCenters {
			if d.Availability != "NONE" {
				sites = append(sites, d.ID)
			}
		}
		if len(sites) > 0 { // without the sites RunPod answers "no longer any instances available"
			offers = append(offers, provider.Offer{ID: c.ID, Card: c.ID, Price: math.Round(c.Price.SecurePerVCPU*n*1e6) / 1e6, Sites: sites})
		}
	}
	return offers, nil
}

// listed is the pod as the list gives it: the address once assigned, the price and when it was rented.
func (p *pod) listed() provider.Listed {
	l := provider.Listed{ID: p.ID, Name: p.Name, Price: p.Cost}
	l.Target, _ = p.target()
	// "2026-12-10 08:30:00.123 +0000 UTC"; the fraction is accepted without being in the layout.
	for _, layout := range []string{"2006-01-02 15:04:05 -0700 MST", time.RFC3339} {
		if t, err := time.Parse(layout, p.CreatedAt); err == nil {
			l.Created = t
			break
		}
	}
	return l
}
