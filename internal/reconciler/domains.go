package reconciler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/certmanager"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

func ManagedHostname(serviceSlug, environmentSlug, projectSlug, publicSuffix string) string {
	suffix := strings.Trim(strings.ToLower(strings.TrimSpace(publicSuffix)), ".")
	if suffix == "" {
		suffix = "flotilla.local"
	}
	return strings.ToLower(strings.TrimSpace(serviceSlug)) + "." +
		strings.ToLower(strings.TrimSpace(environmentSlug)) + "." +
		strings.ToLower(strings.TrimSpace(projectSlug)) + "." + suffix
}

func (c *Controller) SetCertManager(m *certmanager.Manager) {
	c.certs = m
}

func (c *Controller) CertManager() *certmanager.Manager {
	return c.certs
}

func (c *Controller) SetPublicAddress(address string) {
	c.publicAddress = strings.TrimSpace(address)
}

func (c *Controller) PublicAddress() string {
	return c.publicAddress
}

func (c *Controller) SetPublicDomain(domain string) {
	c.publicDomain = strings.Trim(strings.ToLower(strings.TrimSpace(domain)), ".")
}

func (c *Controller) PublicDomain() string {
	return c.publicDomain
}

func (c *Controller) SetLocalTest(enabled bool) {
	c.localTest = enabled
}

func (c *Controller) SetLocalTLS(certFile, keyFile string) {
	c.localTLSCert = strings.TrimSpace(certFile)
	c.localTLSKey = strings.TrimSpace(keyFile)
}

func isManagedDomain(d *store.Domain) bool {
	return d.Managed || d.Type == store.DomainManaged
}

func (c *Controller) applyDNSTarget(d *store.Domain) {
	if c.publicAddress == "" {
		return
	}
	d.DNSVerificationTarget = c.publicAddress
	d.DNSInstructions = certmanager.DNSInstructions(d.Hostname, c.publicAddress)
}

func (c *Controller) AddDomain(ctx context.Context, serviceID store.ServiceID, rawHostname string) (*store.Domain, error) {
	unlock := c.lockService(serviceID)
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		unlock()
		return nil, err
	}
	host, err := certmanager.NormalizeHostname(rawHostname)
	if err != nil {
		unlock()
		return nil, fmt.Errorf("%w: invalid hostname", ErrValidation)
	}
	reserved := strings.Trim(strings.ToLower(c.publicDomain), ".")
	if reserved == "" {
		reserved = strings.Trim(strings.ToLower(c.publicSuffix), ".")
	}
	if reserved != "" && (host == "api."+reserved || host == "console."+reserved) {
		unlock()
		return nil, fmt.Errorf("%w: hostname is reserved for a system route", ErrValidation)
	}
	if c.publicAddress == "" {
		unlock()
		return nil, fmt.Errorf("%w: public address is not configured", ErrValidation)
	}
	all, err := c.st.ListAllDomains(ctx)
	if err != nil {
		unlock()
		return nil, err
	}
	for _, existing := range all {
		if strings.EqualFold(existing.Hostname, host) {
			unlock()
			return nil, fmt.Errorf("%w: domain hostname already exists", store.ErrConflict)
		}
	}
	now := time.Now().UTC()
	d := &store.Domain{
		ID:                store.DomainID(NewID("dom")),
		ServiceID:         serviceID,
		Hostname:          host,
		Managed:           false,
		Type:              store.DomainCustom,
		Status:            store.DomainPending,
		CertificateStatus: store.CertificatePending,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	c.applyDNSTarget(d)
	if sv.ActiveReleaseID != "" {
		if err := c.ensureNoActiveOperation(ctx, serviceID); err != nil {
			unlock()
			return nil, err
		}
	}
	if err := c.st.CreateDomain(ctx, d); err != nil {
		unlock()
		return nil, err
	}
	op, opErr := c.restartAfterDomainChange(ctx, sv)
	unlock()
	if opErr != nil {
		return nil, opErr
	}
	if err := c.waitConfigOperation(ctx, op); err != nil {
		return nil, err
	}
	return d, nil
}

func (c *Controller) restartAfterDomainChange(ctx context.Context, sv *store.Service) (*store.Operation, error) {
	if sv.ActiveReleaseID == "" {
		return nil, nil
	}
	if err := c.ensureNoActiveOperation(ctx, sv.ID); err != nil {
		return nil, err
	}
	return c.startRestartLocked(ctx, sv)
}

func (c *Controller) DeleteDomain(ctx context.Context, serviceID store.ServiceID, domainID store.DomainID) error {
	unlock := c.lockService(serviceID)
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		unlock()
		return err
	}
	d, err := c.st.GetDomain(ctx, domainID)
	if errors.Is(err, store.ErrNotFound) {
		if host, nerr := certmanager.NormalizeHostname(string(domainID)); nerr == nil {
			d, err = c.st.GetDomainByHostname(ctx, host)
		}
	}
	if err != nil {
		unlock()
		return err
	}
	if d.ServiceID != serviceID {
		unlock()
		return store.ErrNotFound
	}
	if isManagedDomain(d) {
		unlock()
		return fmt.Errorf("%w: managed hostname cannot be deleted", ErrValidation)
	}
	if sv.ActiveReleaseID != "" {
		if err := c.ensureNoActiveOperation(ctx, serviceID); err != nil {
			unlock()
			return err
		}
	}
	if c.certs != nil {
		if err := c.certs.Remove(d.Hostname); err != nil {
			unlock()
			return err
		}
	}
	if err := c.st.DeleteDomain(ctx, d.ID); err != nil {
		unlock()
		return err
	}
	if c.ng != nil {
		c.ng.SetCertificate(d.Hostname, "", "")
	}
	if sv.ActiveReleaseID == "" {
		unlock()
		return nil
	}
	op, err := c.startRestartLocked(ctx, sv)
	unlock()
	if err != nil {
		return err
	}
	return c.waitConfigOperation(ctx, op)
}

func (c *Controller) ListDomains(ctx context.Context, serviceID store.ServiceID) ([]*store.Domain, error) {
	domains, err := c.st.ListDomains(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	if domains == nil {
		domains = []*store.Domain{}
	}
	return domains, nil
}

func (c *Controller) VerifyDomain(ctx context.Context, serviceID store.ServiceID, domainID store.DomainID) (*store.Domain, error) {
	unlock := c.lockService(serviceID)
	d, err := c.st.GetDomain(ctx, domainID)
	if err != nil {
		unlock()
		return nil, err
	}
	if d.ServiceID != serviceID {
		unlock()
		return nil, store.ErrNotFound
	}
	if c.certs == nil {
		unlock()
		return nil, fmt.Errorf("%w: certificate manager is not configured", ErrValidation)
	}
	if err := c.certs.VerifyDNS(ctx, d.Hostname, c.publicAddress); err != nil {
		d.Status = store.DomainError
		d.CertificateError = err.Error()
		d.UpdatedAt = time.Now().UTC()
		if uerr := c.st.UpdateDomain(ctx, d); uerr != nil {
			unlock()
			return nil, uerr
		}
		unlock()
		return nil, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	if isManagedDomain(d) {
		d.Status = store.DomainActive
	} else {
		d.Status = store.DomainVerified
	}
	d.CertificateError = ""
	d.UpdatedAt = time.Now().UTC()
	if err := c.st.UpdateDomain(ctx, d); err != nil {
		unlock()
		return nil, err
	}
	unlock()
	changed := c.processDomainCertificate(ctx, domainID)
	if changed {
		c.reconcileDomainService(ctx, serviceID)
	}
	updated, err := c.st.GetDomain(ctx, domainID)
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func (c *Controller) RenewCertificates(ctx context.Context) {
	if c.certs == nil {
		return
	}
	domains, err := c.st.ListAllDomains(ctx)
	if err != nil {
		return
	}
	sort.Slice(domains, func(i, j int) bool { return domains[i].ID < domains[j].ID })
	changedServices := map[store.ServiceID]bool{}
	for _, snap := range domains {
		if c.processDomainCertificate(ctx, snap.ID) {
			changedServices[snap.ServiceID] = true
		}
	}
	for sid := range changedServices {
		c.reconcileDomainService(ctx, sid)
	}
	c.renewSystemCertificates(ctx)
}

func (c *Controller) reconcileDomainService(ctx context.Context, serviceID store.ServiceID) {
	sv, err := c.st.GetService(ctx, serviceID)
	if err != nil {
		return
	}
	target := sv.DesiredReleaseID
	if target == "" {
		target = sv.ActiveReleaseID
	}
	if target == "" {
		return
	}
	unlock, ok := c.tryLockService(serviceID)
	if !ok {
		return
	}
	defer unlock()
	if _, err := c.st.GetService(ctx, serviceID); err != nil {
		return
	}
	c.reconcileActiveRelease(ctx, serviceID, target)
}

func (c *Controller) renewSystemCertificates(ctx context.Context) {
	if c.certs == nil || c.publicDomain == "" || strings.HasSuffix(c.publicDomain, ".test") {
		return
	}
	hosts := []string{"api." + c.publicDomain, "console." + c.publicDomain}
	c.systemCertMu.Lock()
	defer c.systemCertMu.Unlock()
	if c.systemCertRetry == nil {
		c.systemCertRetry = map[string]systemCertRetryState{}
	}
	changed := false
	for _, host := range hosts {
		if c.renewSystemCertificate(ctx, host) {
			changed = true
		}
	}
	now := c.certs.Now()
	needRefresh := changed
	if c.systemRouteDirty && (c.systemRouteNext.IsZero() || !now.Before(c.systemRouteNext)) {
		needRefresh = true
	}
	if needRefresh && c.ng != nil {
		if err := c.ng.RefreshSystemRoutes(); err != nil {
			c.systemRouteDirty = true
			c.systemRouteAttempts++
			c.systemRouteNext = c.certs.NextAttempt(now, c.systemRouteAttempts)
			c.logf("refresh system routes: %v", err)
		} else {
			c.systemRouteDirty = false
			c.systemRouteAttempts = 0
			c.systemRouteNext = time.Time{}
		}
	}
}

func (c *Controller) renewSystemCertificate(ctx context.Context, host string) bool {
	now := c.certs.Now()
	retry := c.systemCertRetry[host]
	issued, loadErr := c.certs.Load(host)
	if loadErr == nil && !c.certs.RenewalDue(issued.NotAfter) {
		needsRender := c.ng != nil && !c.ng.CertificateConfigured(host)
		if c.ng != nil {
			c.ng.SetCertificate(host, issued.CertificatePath, issued.KeyPath)
		}
		delete(c.systemCertRetry, host)
		return needsRender
	}
	needsRender := false
	if loadErr == nil && c.ng != nil {
		needsRender = !c.ng.CertificateConfigured(host)
		c.ng.SetCertificate(host, issued.CertificatePath, issued.KeyPath)
	}
	if !retry.next.IsZero() && now.Before(retry.next) {
		return needsRender
	}
	fail := func(err error) bool {
		state := c.systemCertRetry[host]
		state.attempts++
		state.next = c.certs.NextAttempt(now, state.attempts)
		c.systemCertRetry[host] = state
		c.logf("certificate issuance for %s failed (attempt %d): %v", host, state.attempts, err)
		return needsRender
	}
	if err := c.certs.VerifyDNS(ctx, host, c.publicAddress); err != nil {
		return fail(err)
	}
	issued, err := c.certs.Obtain(ctx, host)
	if err != nil {
		return fail(err)
	}
	delete(c.systemCertRetry, host)
	if c.ng != nil {
		c.ng.SetCertificate(host, issued.CertificatePath, issued.KeyPath)
	}
	return true
}

func (c *Controller) processDomainCertificate(ctx context.Context, domainID store.DomainID) bool {
	unlock := c.lockServiceForDomain(ctx, domainID)
	if unlock == nil {
		return false
	}
	defer unlock()
	d, err := c.st.GetDomain(ctx, domainID)
	if err != nil {
		return false
	}
	if strings.HasSuffix(strings.ToLower(d.Hostname), ".test") {
		return c.processLocalCertificate(ctx, d)
	}
	now := c.certs.Now()
	issued, loadErr := c.certs.Load(d.Hostname)
	if loadErr == nil && !c.certs.RenewalDue(issued.NotAfter) {
		if !isManagedDomain(d) && d.Status == store.DomainPending {
			if d.CertificateNextAttempt != nil && now.Before(*d.CertificateNextAttempt) {
				return false
			}
			if err := c.certs.VerifyDNS(ctx, d.Hostname, c.publicAddress); err != nil {
				c.recordCertificateFailure(ctx, d, now, err)
				return true
			}
		}
		needsRender := c.ng != nil && !c.ng.CertificateConfigured(d.Hostname)
		changed := c.recordCertificateLoaded(ctx, d, issued, now)
		if c.ng != nil {
			c.ng.SetCertificate(d.Hostname, issued.CertificatePath, issued.KeyPath)
		}
		return changed || needsRender
	}
	if d.CertificateNextAttempt != nil && now.Before(*d.CertificateNextAttempt) {
		return false
	}
	if loadErr == nil {
		expires := issued.NotAfter
		d.CertificateExpiresAt = &expires
		if d.CertificateStatus != store.CertificateError && d.CertificateStatus != store.CertificateRenewing {
			d.CertificateStatus = store.CertificateActive
		}
		if c.ng != nil {
			c.ng.SetCertificate(d.Hostname, issued.CertificatePath, issued.KeyPath)
		}
	} else if !errors.Is(loadErr, os.ErrNotExist) {
		d.CertificateStatus = store.CertificateError
		d.CertificateError = loadErr.Error()
	}
	if err := c.certs.VerifyDNS(ctx, d.Hostname, c.publicAddress); err != nil {
		c.recordCertificateFailure(ctx, d, now, err)
		return true
	}
	if isManagedDomain(d) {
		d.Status = store.DomainActive
	} else {
		d.Status = store.DomainVerified
	}
	issued, err = c.certs.Obtain(ctx, d.Hostname)
	if err != nil {
		c.recordCertificateFailure(ctx, d, now, err)
		return true
	}
	expires := issued.NotAfter
	d.CertificateStatus = store.CertificateActive
	d.CertificateExpiresAt = &expires
	d.CertificateError = ""
	d.CertificateAttempts = 0
	d.CertificateNextAttempt = nil
	d.UpdatedAt = now
	if c.ng != nil {
		c.ng.SetCertificate(d.Hostname, issued.CertificatePath, issued.KeyPath)
	}
	if err := c.st.UpdateDomain(ctx, d); err != nil {
		c.logf("update domain certificate %s: %v", d.Hostname, err)
		return false
	}
	return true
}

func (c *Controller) lockServiceForDomain(ctx context.Context, domainID store.DomainID) func() {
	d, err := c.st.GetDomain(ctx, domainID)
	if err != nil {
		return nil
	}
	return c.lockService(d.ServiceID)
}

func (c *Controller) processLocalCertificate(ctx context.Context, d *store.Domain) bool {
	if c.certs == nil || c.localTLSCert == "" || c.localTLSKey == "" {
		return false
	}
	now := c.certs.Now()
	dnsTarget := d.DNSVerificationTarget
	instructions := d.DNSInstructions
	c.applyDNSTarget(d)
	dnsChanged := d.DNSVerificationTarget != dnsTarget || d.DNSInstructions != instructions
	notBefore, notAfter, err := certmanager.ValidateCertificateFiles(d.Hostname, c.localTLSCert, c.localTLSKey)
	if err == nil && (now.Before(notBefore) || !now.Before(notAfter)) {
		err = errors.New("certificate is expired or not yet valid")
	}
	if err != nil {
		if d.CertificateNextAttempt != nil && now.Before(*d.CertificateNextAttempt) {
			if dnsChanged {
				d.UpdatedAt = now
				if uerr := c.st.UpdateDomain(ctx, d); uerr != nil {
					c.logf("update domain %s: %v", d.Hostname, uerr)
				}
			}
			return dnsChanged
		}
		c.recordCertificateFailure(ctx, d, now, err)
		return true
	}
	issued := &certmanager.Issued{
		CertificatePath: c.localTLSCert,
		KeyPath:         c.localTLSKey,
		NotBefore:       notBefore,
		NotAfter:        notAfter,
	}
	needsRender := c.ng != nil && !c.ng.CertificateConfigured(d.Hostname)
	changed := c.recordCertificateLoaded(ctx, d, issued, now)
	if !changed && dnsChanged {
		d.UpdatedAt = now
		if err := c.st.UpdateDomain(ctx, d); err != nil {
			c.logf("update domain %s: %v", d.Hostname, err)
		}
		changed = true
	}
	if c.ng != nil {
		c.ng.SetCertificate(d.Hostname, c.localTLSCert, c.localTLSKey)
	}
	return changed || needsRender
}

func (c *Controller) recordCertificateLoaded(ctx context.Context, d *store.Domain, issued *certmanager.Issued, now time.Time) bool {
	expires := issued.NotAfter
	desiredStatus := store.DomainVerified
	if isManagedDomain(d) {
		desiredStatus = store.DomainActive
	}
	changed := d.CertificateStatus != store.CertificateActive ||
		d.CertificateExpiresAt == nil || !d.CertificateExpiresAt.Equal(expires) ||
		d.CertificateError != "" || d.CertificateAttempts != 0 || d.CertificateNextAttempt != nil ||
		d.Status != desiredStatus
	d.CertificateStatus = store.CertificateActive
	d.CertificateExpiresAt = &expires
	d.CertificateError = ""
	d.CertificateAttempts = 0
	d.CertificateNextAttempt = nil
	d.Status = desiredStatus
	if changed {
		d.UpdatedAt = now
		if err := c.st.UpdateDomain(ctx, d); err != nil {
			c.logf("update domain %s: %v", d.Hostname, err)
			return false
		}
	}
	return changed
}

func (c *Controller) recordCertificateFailure(ctx context.Context, d *store.Domain, now time.Time, cause error) {
	d.CertificateStatus = store.CertificateError
	d.CertificateError = cause.Error()
	d.CertificateAttempts++
	next := c.certs.NextAttempt(now, d.CertificateAttempts)
	d.CertificateNextAttempt = &next
	d.UpdatedAt = now
	if err := c.st.UpdateDomain(ctx, d); err != nil {
		c.logf("update domain failure %s: %v", d.Hostname, err)
		return
	}
	c.logf("certificate issuance for %s failed (attempt %d, next %s): %v", d.Hostname, d.CertificateAttempts, next.Format(time.RFC3339), cause)
}
