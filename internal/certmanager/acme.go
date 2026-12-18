package certmanager

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/acme"
)

type acmeClient struct {
	manager *Manager
}

func (a *acmeClient) accountKey() (*rsa.PrivateKey, error) {
	path := filepath.Join(a.manager.dir, "account.key")
	data, err := os.ReadFile(path)
	if err == nil {
		block, _ := pem.Decode(data)
		if block == nil {
			return nil, errors.New("invalid ACME account key")
		}
		if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
			return key, nil
		}
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		key, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("invalid ACME account key type")
		}
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	der := x509.MarshalPKCS1PrivateKey(key)
	block := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: der})
	if err := writePrivateFileAtomic(path, block); err != nil {
		return nil, err
	}
	return key, nil
}

func (a *acmeClient) Obtain(ctx context.Context, hostname string, solver HTTPChallengeSolver) (*Material, error) {
	accountKey, err := a.accountKey()
	if err != nil {
		return nil, err
	}
	client := &acme.Client{Key: accountKey, DirectoryURL: a.manager.directory}
	accountURLPath := filepath.Join(a.manager.dir, "account.url")
	if existing, readErr := os.ReadFile(accountURLPath); readErr == nil && strings.TrimSpace(string(existing)) != "" {
		client.KID = acme.KeyID(strings.TrimSpace(string(existing)))
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return nil, readErr
	} else {
		acct, err := client.Register(ctx, &acme.Account{Contact: []string{"mailto:" + a.manager.email}}, func(string) bool { return true })
		if err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
			return nil, fmt.Errorf("acme register: %w", err)
		}
		if acct != nil && acct.URI != "" {
			if err := writePrivateFileAtomic(accountURLPath, []byte(acct.URI+"\n")); err != nil {
				return nil, err
			}
			client.KID = acme.KeyID(acct.URI)
		}
	}
	order, err := client.AuthorizeOrder(ctx, acme.DomainIDs(hostname))
	if err != nil {
		return nil, fmt.Errorf("acme order: %w", err)
	}
	for _, authzURL := range order.AuthzURLs {
		authz, err := client.GetAuthorization(ctx, authzURL)
		if err != nil {
			return nil, err
		}
		if authz.Status == acme.StatusValid {
			continue
		}
		if authz.Status != acme.StatusPending {
			return nil, fmt.Errorf("acme authorization %s status %s", authz.Identifier.Value, authz.Status)
		}
		var challenge *acme.Challenge
		for _, candidate := range authz.Challenges {
			if candidate.Type == "http-01" {
				challenge = candidate
				break
			}
		}
		if challenge == nil {
			return nil, errors.New("acme server offered no http-01 challenge")
		}
		keyAuth, err := client.HTTP01ChallengeResponse(challenge.Token)
		if err != nil {
			return nil, err
		}
		if err := solver.Present(ctx, hostname, challenge.Token, keyAuth); err != nil {
			return nil, err
		}
		_, acceptErr := client.Accept(ctx, challenge)
		var waitErr error
		if acceptErr == nil {
			_, waitErr = client.WaitAuthorization(ctx, authz.URI)
		}
		removeErr := solver.Remove(ctx, hostname, challenge.Token)
		if acceptErr != nil {
			return nil, acceptErr
		}
		if waitErr != nil {
			return nil, waitErr
		}
		if removeErr != nil {
			return nil, removeErr
		}
	}
	order, err = client.WaitOrder(ctx, order.URI)
	if err != nil {
		return nil, err
	}
	if order.Status != acme.StatusReady && order.Status != acme.StatusValid {
		return nil, fmt.Errorf("acme order status %s", order.Status)
	}
	certKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(certKey)
	if err != nil {
		return nil, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:  pkix.Name{CommonName: hostname},
		DNSNames: []string{hostname},
	}, certKey)
	if err != nil {
		return nil, err
	}
	chain, _, err := client.CreateCertFromOrder(ctx, order, csrDER, true)
	if err != nil {
		return nil, err
	}
	if len(chain) == 0 {
		return nil, errors.New("acme returned no certificate")
	}
	var certPEM strings.Builder
	for _, der := range chain {
		block := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		certPEM.Write(block)
	}
	leaf, err := x509.ParseCertificate(chain[0])
	if err != nil {
		return nil, err
	}
	return &Material{
		CertificatePEM: []byte(certPEM.String()),
		PrivateKeyPEM:  keyPEM,
		NotBefore:      leaf.NotBefore,
		NotAfter:       leaf.NotAfter,
	}, nil
}
