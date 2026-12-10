// Package runpod is RunPod's REST API as a provider.API: Secure Cloud only. The key goes into the Authorization header
// and nowhere else.
package runpod

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"

	"github.com/efi0ng/agent-factory-tooling/internal/podssh"
	"github.com/efi0ng/agent-factory-tooling/internal/provider"
	"github.com/efi0ng/agent-factory-tooling/internal/provider/rest"
	"github.com/efi0ng/agent-factory-tooling/internal/watchdog"
)

// BaseURL is RunPod's API.
const BaseURL = "https://api.runpod.io/v2"

// selfRemoval uses what RunPod puts in the container's environment: the pod's own key and id, never the account's.
const selfRemoval = `  key=$(pod_env RUNPOD_API_KEY); id=$(pod_env RUNPOD_POD_ID)
  curl -fsS -X DELETE -H "Authorization: Bearer $key" "https://api.runpod.io/v2/pods/$id" >/dev/null`

// API is RunPod with one account key.
type API struct{ c *rest.Client }

// New is RunPod at base (BaseURL, or a test's server).
func New(base, key string) *API { return &API{rest.New(base, key, "RunPod")} }

// Rest is the HTTP client, for a test to adjust.
func (a *API) Rest() *rest.Client { return a.c }

func (a *API) Name() string        { return "runpod" }
func (a *API) OwnSSH() bool        { return true }
func (a *API) SelfRemoval() string { return selfRemoval }

type gpu struct {
	ID     string `json:"id"`
	Secure bool   `json:"secure"`
	Price  struct {
		Secure float64 `json:"secure"`
	} `json:"price"`
	DataCenters []struct {
		ID           string `json:"id"`
		Availability string `json:"availability"`
	} `json:"dataCenters"`
}

func (a *API) Offers(ctx context.Context, w provider.Want) ([]provider.Offer, error) {
	var out struct {
		GPUs []gpu `json:"gpus"`
	}
	q := url.Values{"include": {"AVAILABILITY"}, "product": {"POD"}, "cloud": {"SECURE"}}
	if _, err := a.c.Do(ctx, http.MethodGet, "/catalog/gpus?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	var offers []provider.Offer
	for _, g := range out.GPUs {
		if !g.Secure || g.Price.Secure <= 0 || !slices.Contains(w.Cards, g.ID) {
			continue
		}
		var sites []string
		for _, d := range g.DataCenters {
			if d.Availability != "NONE" {
				sites = append(sites, d.ID)
			}
		}
		if len(sites) > 0 {
			offers = append(offers, provider.Offer{ID: g.ID, Card: g.ID, Price: g.Price.Secure, Sites: sites})
		}
	}
	return offers, nil
}

func (a *API) Create(ctx context.Context, o provider.Offer, s provider.Spec) (string, error) {
	body := map[string]any{
		"name": s.Name, "cloud": "SECURE", "dataCenterIds": o.Sites,
		"image": s.Image, "disk": s.DiskGB, "ports": []string{"22/tcp"},
		"entrypoint": []string{"bash", "-c"}, "cmd": []string{s.Boot},
		"env": map[string]string{watchdog.KeysVariable: s.KeysB64},
	}
	if s.Want.CPU { // the memory is not sent: RunPod derives it from the vCPUs
		body["cpu"] = map[string]any{"id": o.Card, "vcpuCount": s.Want.MinVCPUs}
	} else {
		body["gpu"] = gpuRequest(o, s)
		body["env"] = map[string]string{"NVIDIA_DRIVER_CAPABILITIES": "all", watchdog.KeysVariable: s.KeysB64}
	}
	if s.Registry != "" {
		body["registry"] = s.Registry
	}
	var out struct {
		ID string `json:"id"`
	}
	if _, err := a.c.Do(ctx, http.MethodPost, "/pods", body, &out); err != nil {
		return "", err
	}
	if out.ID == "" {
		return "", errors.New("RunPod made a pod but gave no id")
	}
	return out.ID, nil
}

type pod struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Status    string  `json:"status"`
	Cloud     string  `json:"cloud"`
	Cost      float64 `json:"cost"`
	CreatedAt string  `json:"createdAt"`
	DC        string  `json:"dataCenterId"`
	SSH       struct {
		Direct struct {
			Host     string `json:"host"`
			Port     int    `json:"port"`
			Username string `json:"username"`
		} `json:"direct"`
	} `json:"ssh"`
	Runtime struct {
		Ports []struct {
			IP      string `json:"ip"`
			Private int    `json:"private"`
			Public  int    `json:"public"`
		} `json:"ports"`
	} `json:"runtime"`
}

// target is the public SSH port, once RunPod has assigned it.
func (p *pod) target() (podssh.Target, bool) {
	if d := p.SSH.Direct; d.Host != "" {
		return podssh.Target{Address: d.Host, Port: d.Port, User: d.Username}, true
	}
	for _, m := range p.Runtime.Ports {
		if m.Private == 22 && m.Public != 0 && m.IP != "" {
			return podssh.Target{Address: m.IP, Port: m.Public, User: "root"}, true
		}
	}
	return podssh.Target{}, false
}

func (a *API) Find(ctx context.Context, id string, o provider.Offer) (*provider.Found, error) {
	var p pod
	if _, err := a.c.Do(ctx, http.MethodGet, "/pods/"+url.PathEscape(id), nil, &p); err != nil {
		return nil, err
	}
	switch p.Status {
	case "ERROR", "EXITED", "TERMINATED":
		return nil, fmt.Errorf("the rented pod stopped while starting (%s)", p.Status)
	case "RUNNING":
	default:
		return nil, nil
	}
	target, ok := p.target()
	if !ok {
		return nil, nil
	}
	if p.Cloud != "SECURE" || !slices.Contains(o.Sites, p.DC) {
		return nil, errors.New("the pod started outside what was asked (Secure Cloud, the offered sites)")
	}
	return &provider.Found{Target: target, Price: p.Cost}, nil
}

func (a *API) List(ctx context.Context) ([]provider.Listed, error) {
	var listed []provider.Listed
	cursor := ""
	for {
		q := url.Values{"limit": {"100"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var page struct {
			Pods       []pod `json:"pods"`
			Pagination struct {
				HasNext    bool   `json:"hasNextPage"`
				NextCursor string `json:"nextCursor"`
			} `json:"pagination"`
		}
		if _, err := a.c.Do(ctx, http.MethodGet, "/pods?"+q.Encode(), nil, &page); err != nil {
			return nil, err
		}
		for _, p := range page.Pods {
			listed = append(listed, p.listed())
		}
		if !page.Pagination.HasNext {
			return listed, nil
		}
		cursor = page.Pagination.NextCursor
	}
}

func (a *API) Remove(ctx context.Context, id string) error {
	status, err := a.c.Do(ctx, http.MethodDelete, "/pods/"+url.PathEscape(id), nil, nil)
	if status == http.StatusNotFound {
		return nil
	}
	return err
}
