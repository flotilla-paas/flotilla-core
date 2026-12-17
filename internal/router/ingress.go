package router

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Ingress talks to the Abacus platform to allocate public *.abacusai.cloud
// hostnames via the addPersonalAgentComputerHostname API, using credentials
// read from the IMDSv2 metadata service.
type Ingress struct {
	apiBase   string
	apiKey    string
	pacID     string
	publicSfx string
	hc        *http.Client
}

type metadata struct {
	APIBaseURL string `json:"api_base_url"`
	APIKey     string `json:"abacus_api_key"`
	PacID      string `json:"personal_agent_computer_id"`
	Ingress    struct {
		Port      int      `json:"port"`
		Hostnames []string `json:"hostnames"`
	} `json:"http_ingress_settings"`
	PublicURLEnabled bool `json:"public_url_enabled"`
}

func fetchMetadata() (*metadata, error) {
	hc := &http.Client{Timeout: 3 * time.Second}
	req, err := http.NewRequest(http.MethodPut, "http://169.254.169.254/latest/api/token", nil)
	if err != nil {
		return nil, fmt.Errorf("imds token request: %w", err)
	}
	req.Header.Set("X-abacus-vm-metadata-token-ttl-seconds", "21600")
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("imds token: %w", err)
	}
	if resp.StatusCode >= 300 {
		if closeErr := resp.Body.Close(); closeErr != nil {
			return nil, fmt.Errorf("imds token status %d (close: %v)", resp.StatusCode, closeErr)
		}
		return nil, fmt.Errorf("imds token status %d", resp.StatusCode)
	}
	tok, err := io.ReadAll(resp.Body)
	if closeErr := resp.Body.Close(); closeErr != nil && err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, fmt.Errorf("imds token read: %w", err)
	}

	req, err = http.NewRequest(http.MethodGet, "http://169.254.169.254/latest/user-data", nil)
	if err != nil {
		return nil, fmt.Errorf("imds user-data request: %w", err)
	}
	req.Header.Set("X-abacus-vm-metadata-token", string(tok))
	resp, err = hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("imds user-data: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("imds user-data status %d", resp.StatusCode)
	}
	var m metadata
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		return nil, fmt.Errorf("decode user-data: %w", err)
	}
	return &m, nil
}

// NewIngress builds an Ingress client from VM metadata.
func NewIngress(publicSuffix string) (*Ingress, error) {
	m, err := fetchMetadata()
	if err != nil {
		return nil, err
	}
	return &Ingress{
		apiBase:   m.APIBaseURL,
		apiKey:    m.APIKey,
		pacID:     m.PacID,
		publicSfx: publicSuffix,
		hc:        &http.Client{Timeout: 30 * time.Second},
	}, nil
}

// ExistingHostnames returns hostnames already routed to this VM.
func ExistingHostnames() ([]string, error) {
	m, err := fetchMetadata()
	if err != nil {
		return nil, err
	}
	return m.Ingress.Hostnames, nil
}

// AllocateHostname registers a new <sub>.<publicSuffix> hostname for this VM and
// returns the full hostname. Idempotent-ish: if the API reports it already
// exists, the hostname is still returned.
func (i *Ingress) AllocateHostname(ctx context.Context, sub string) (string, error) {
	host := sub + "." + i.publicSfx
	form := url.Values{}
	form.Set("personalAgentComputerId", i.pacID)
	form.Set("hostname", host)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		i.apiBase+"/api/addPersonalAgentComputerHostname", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("apiKey", i.apiKey)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := i.hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("addHostname %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	// Accept both {"success":true,...} and already-exists responses.
	var r struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return "", fmt.Errorf("addHostname response: %w", err)
	}
	if !r.Success && r.Error != "" && !strings.Contains(strings.ToLower(r.Error), "exist") {
		return "", fmt.Errorf("addHostname: %s", r.Error)
	}
	return host, nil
}
