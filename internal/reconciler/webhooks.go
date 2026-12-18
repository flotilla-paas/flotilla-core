package reconciler

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/store"
)

const defaultWebhookRef = "main"

func NormalizeWebhookRef(ref string) string {
	return strings.TrimPrefix(strings.TrimSpace(ref), "refs/heads/")
}

func configuredWebhookRef(ref string) string {
	r := strings.TrimSpace(ref)
	if r == "" {
		return defaultWebhookRef
	}
	return r
}

func (c *Controller) newWebhookSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "whsec_" + base64.RawURLEncoding.EncodeToString(b), nil
}

func (c *Controller) createWebhookConfigLocked(ctx context.Context, sv *store.Service, ref string) (*store.WebhookConfig, string, error) {
	if c.sealer == nil {
		return nil, "", errors.New("webhook sealer unavailable")
	}
	raw, err := c.newWebhookSecret()
	if err != nil {
		return nil, "", err
	}
	sealed, err := c.sealer.Seal(raw)
	if err != nil {
		return nil, "", err
	}
	now := time.Now().UTC()
	cfg := &store.WebhookConfig{
		ServiceID:    sv.ID,
		Ref:          configuredWebhookRef(ref),
		SecretSealed: sealed,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := c.st.CreateWebhookConfig(ctx, cfg); err != nil {
		return nil, "", err
	}
	return cfg, raw, nil
}

func (c *Controller) EnsureWebhookConfig(ctx context.Context, serviceID store.ServiceID) (*store.WebhookConfig, string, error) {
	return c.ensureWebhookConfig(ctx, serviceID, nil)
}

func (c *Controller) ConfigureWebhook(ctx context.Context, serviceID store.ServiceID, ref *string) (*store.WebhookConfig, string, error) {
	return c.ensureWebhookConfig(ctx, serviceID, ref)
}

func (c *Controller) ensureWebhookConfig(ctx context.Context, serviceID store.ServiceID, ref *string) (*store.WebhookConfig, string, error) {
	unlock := c.lockService(serviceID)
	defer unlock()
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		return nil, "", err
	}
	cfg, err := c.st.GetWebhookConfig(ctx, serviceID)
	if err == nil {
		if ref != nil && strings.TrimSpace(*ref) != "" {
			cfg.Ref = strings.TrimSpace(*ref)
			cfg.UpdatedAt = time.Now().UTC()
			if err := c.st.UpdateWebhookConfig(ctx, cfg); err != nil {
				return nil, "", err
			}
		}
		return cfg, "", nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, "", err
	}
	desired := sv.GitRef
	if ref != nil && strings.TrimSpace(*ref) != "" {
		desired = *ref
	}
	return c.createWebhookConfigLocked(ctx, sv, desired)
}

func (c *Controller) GetWebhookConfig(ctx context.Context, serviceID store.ServiceID) (*store.WebhookConfig, error) {
	cfg, _, err := c.EnsureWebhookConfig(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Controller) OpenWebhookConfig(ctx context.Context, serviceID store.ServiceID) (*store.WebhookConfig, string, error) {
	cfg, err := c.GetWebhookConfig(ctx, serviceID)
	if err != nil {
		return nil, "", err
	}
	if c.sealer == nil {
		return nil, "", errors.New("webhook sealer unavailable")
	}
	secret, err := c.sealer.Open(cfg.SecretSealed)
	if err != nil {
		return nil, "", fmt.Errorf("open webhook secret: %w", err)
	}
	return cfg, secret, nil
}

func (c *Controller) RotateWebhookSecret(ctx context.Context, serviceID store.ServiceID, ref *string) (*store.WebhookConfig, string, error) {
	unlock := c.lockService(serviceID)
	defer unlock()
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		return nil, "", err
	}
	cfg, err := c.st.GetWebhookConfig(ctx, serviceID)
	if errors.Is(err, store.ErrNotFound) {
		desired := sv.GitRef
		if ref != nil && strings.TrimSpace(*ref) != "" {
			desired = *ref
		}
		return c.createWebhookConfigLocked(ctx, sv, desired)
	}
	if err != nil {
		return nil, "", err
	}
	if c.sealer == nil {
		return nil, "", errors.New("webhook sealer unavailable")
	}
	raw, err := c.newWebhookSecret()
	if err != nil {
		return nil, "", err
	}
	sealed, err := c.sealer.Seal(raw)
	if err != nil {
		return nil, "", err
	}
	now := time.Now().UTC()
	if ref != nil && strings.TrimSpace(*ref) != "" {
		cfg.Ref = strings.TrimSpace(*ref)
	}
	cfg.SecretSealed = sealed
	cfg.UpdatedAt = now
	cfg.RotatedAt = &now
	if err := c.st.UpdateWebhookConfig(ctx, cfg); err != nil {
		return nil, "", err
	}
	return cfg, raw, nil
}

func (c *Controller) SetWebhookRef(ctx context.Context, serviceID store.ServiceID, ref string) error {
	cfg, err := c.st.GetWebhookConfig(ctx, serviceID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	cfg.Ref = configuredWebhookRef(ref)
	cfg.UpdatedAt = time.Now().UTC()
	return c.st.UpdateWebhookConfig(ctx, cfg)
}
