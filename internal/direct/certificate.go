package direct

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"time"

	"golang.org/x/crypto/acme"
)

// DirectoryURL is the certificate authority. A variable for tests.
var DirectoryURL = acme.LetsEncryptURL

// settle is how long a new DNS record gets to be everywhere the authority
// looks. A variable for tests.
var settle = 20 * time.Second

// renewWithin is how much life a certificate has left when it is replaced,
// which leaves a month of failures before anybody notices.
const renewWithin = 30 * 24 * time.Hour

// obtain gets a certificate for a name by putting a record in its DNS.
//
// DNS rather than an answer over HTTP, because the port the authority would
// knock on is one a household has rarely got to spare. prove is given the
// records to publish.
func obtain(ctx context.Context, account crypto.Signer, host string, prove func(context.Context, []string) error) (certPEM, keyPEM []byte, err error) {
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment}
	defer transport.CloseIdleConnections()
	client := &acme.Client{
		Key: account, DirectoryURL: DirectoryURL, UserAgent: "bask-media-server",
		HTTPClient: &http.Client{Timeout: 30 * time.Second, Transport: transport},
	}
	if _, err := client.Register(ctx, &acme.Account{}, acme.AcceptTOS); err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return nil, nil, fmt.Errorf("register with the certificate authority: %w", err)
	}
	order, err := client.AuthorizeOrder(ctx, acme.DomainIDs(host))
	if err != nil {
		return nil, nil, fmt.Errorf("order a certificate: %w", err)
	}

	var pending []*acme.Challenge
	var authorizations, records []string
	for _, address := range order.AuthzURLs {
		authorization, err := client.GetAuthorization(ctx, address)
		if err != nil {
			return nil, nil, fmt.Errorf("order a certificate: %w", err)
		}
		if authorization.Status == acme.StatusValid {
			continue
		}
		for _, challenge := range authorization.Challenges {
			if challenge.Type != "dns-01" {
				continue
			}
			record, err := client.DNS01ChallengeRecord(challenge.Token)
			if err != nil {
				return nil, nil, fmt.Errorf("prove the name: %w", err)
			}
			pending, records = append(pending, challenge), append(records, record)
			authorizations = append(authorizations, authorization.URI)
		}
	}
	if len(pending) > 0 {
		if err := prove(ctx, records); err != nil {
			return nil, nil, fmt.Errorf("prove the name: %w", err)
		}
		select {
		case <-time.After(settle):
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
		for _, challenge := range pending {
			if _, err := client.Accept(ctx, challenge); err != nil {
				return nil, nil, fmt.Errorf("prove the name: %w", err)
			}
		}
		for _, address := range authorizations {
			if _, err := client.WaitAuthorization(ctx, address); err != nil {
				return nil, nil, fmt.Errorf("prove the name: %w", err)
			}
		}
	}
	if order, err = client.WaitOrder(ctx, order.URI); err != nil {
		return nil, nil, fmt.Errorf("order a certificate: %w", err)
	}

	// A new key for every certificate: there is no reason to keep the last.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("make a key: %w", err)
	}
	request, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: []string{host}}, key)
	if err != nil {
		return nil, nil, fmt.Errorf("ask for a certificate: %w", err)
	}
	chain, _, err := client.CreateOrderCert(ctx, order.FinalizeURL, request, true)
	if err != nil {
		return nil, nil, fmt.Errorf("collect the certificate: %w", err)
	}
	for _, der := range chain {
		certPEM = append(certPEM, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}
	keyPEM, err = encodeKey(key)
	return certPEM, keyPEM, err
}

func encodeKey(key *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("write a key: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

func decodeKey(encoded string) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(encoded))
	if block == nil {
		return nil, errors.New("no key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("read a key: %w", err)
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("not a key of ours")
	}
	return key, nil
}

// usable is the stored certificate if it is for this name and has life left.
// due says that it ought to be replaced all the same.
func usable(certPEM, keyPEM, host string, now time.Time) (cert *tls.Certificate, due bool) {
	pair, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil || pair.Leaf == nil || pair.Leaf.VerifyHostname(host) != nil || now.After(pair.Leaf.NotAfter) {
		return nil, true
	}
	return &pair, now.Add(renewWithin).After(pair.Leaf.NotAfter)
}
