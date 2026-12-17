package yoone

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/quic"
)

func printable(s string, max int) bool {
	return s != "" && len(s) <= max && utf8.ValidString(s) && strings.TrimSpace(s) == s &&
		strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func fingerprint(pub ed25519.PublicKey) string {
	h := sha256.Sum256(pub)
	return hex.EncodeToString(h[:])
}

func validID(id string) bool {
	_, err := hex.DecodeString(id)
	return err == nil && len(id) == 64 && id == strings.ToLower(id)
}

// Create the seed once, without replacing an existing identity (even on a race).
func identity(dir string) (tls.Certificate, string, error) {
	path := filepath.Join(dir, "identity.key")
	seed, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if err = os.MkdirAll(dir, 0700); err != nil {
			return tls.Certificate{}, "", err
		}
		f, e := os.CreateTemp(dir, ".key-*")
		if e != nil {
			return tls.Certificate{}, "", e
		}
		defer os.Remove(f.Name())
		seed = make([]byte, ed25519.SeedSize)
		rand.Read(seed)
		_, e = f.Write(seed)
		if closeErr := f.Close(); e == nil {
			e = closeErr
		}
		if e != nil {
			return tls.Certificate{}, "", e
		}
		if e = os.Link(f.Name(), path); e != nil && !errors.Is(e, os.ErrExist) {
			return tls.Certificate{}, "", e
		}
		seed, err = os.ReadFile(path)
	}
	if err != nil {
		return tls.Certificate{}, "", err
	}
	if len(seed) != ed25519.SeedSize {
		return tls.Certificate{}, "", errors.New("invalid identity.key length")
	}
	key := ed25519.NewKeyFromSeed(seed)
	pub := key.Public().(ed25519.PublicKey)
	now := time.Now()
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(1, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, key)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, fingerprint(pub), err
}

func remoteID(state tls.ConnectionState) (string, error) {
	if len(state.PeerCertificates) != 1 || state.NegotiatedProtocol != "yoone/1" {
		return "", errors.New("missing Yoone certificate or protocol")
	}
	pub, ok := state.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return "", errors.New("expected an Ed25519 device key")
	}
	return fingerprint(pub), nil
}

func transport(cert tls.Certificate, expected string) *quic.Config {
	cfg := &tls.Config{
		Certificates: []tls.Certificate{cert}, NextProtos: []string{"yoone/1"},
		MinVersion: tls.VersionTLS13, SessionTicketsDisabled: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			id, err := remoteID(cs)
			if err != nil {
				return err
			}
			if expected != "" && (!validID(expected) || id != expected) {
				return errors.New("receiver fingerprint mismatch")
			}
			return nil
		},
	}
	if expected == "" {
		cfg.ClientAuth = tls.RequireAnyClientCert
	} else {
		// Self-signed device keys. VerifyConnection checks the full public key pin
		// instead of using Web PKI. TLS still checks proof of key possession.
		cfg.InsecureSkipVerify = true
	}
	return &quic.Config{TLSConfig: cfg, MaxBidiRemoteStreams: 1, MaxUniRemoteStreams: -1,
		HandshakeTimeout: 6 * time.Second, MaxIdleTimeout: 120 * time.Second}
}
