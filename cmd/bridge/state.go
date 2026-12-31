package main

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

type preference struct {
	Name     string `json:"name"`
	Pinned   bool   `json:"pinned"`
	Archived bool   `json:"archived"`
}
type settings struct {
	Accounts                  []account
	VAPIDPublic, VAPIDPrivate string
	Subscription              json.RawMessage
	Prefs                     map[string]preference
	Device                    string
	Expires                   time.Time
	Certificate, Key          []byte
}

func deviceHash(token string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(token))) }
func (b *bridge) loadState() error {
	root, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(root, "AgentGate")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	b.file = filepath.Join(dir, "bridge.json")
	data, err := os.ReadFile(b.file)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, &b.state)
}
func (b *bridge) save(next settings) error {
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(b.file), "bridge-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), b.file); err != nil {
		return err
	}
	b.state = next
	return nil
}
func (b *bridge) certificate(ip net.IP, key *ecdsa.PrivateKey, der []byte) (tls.Certificate, error) {
	cert, err := x509.ParseCertificate(b.state.Certificate)
	if err == nil && cert.VerifyHostname(ip.String()) == nil && time.Until(cert.NotAfter) > 24*time.Hour {
		saved, err := x509.ParseECPrivateKey(b.state.Key)
		if err != nil {
			return tls.Certificate{}, err
		}
		return tls.Certificate{PrivateKey: saved, Certificate: [][]byte{cert.Raw}}, nil
	}
	next := b.state
	next.Certificate = der
	next.Key, err = x509.MarshalECPrivateKey(key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{PrivateKey: key, Certificate: [][]byte{der}}, b.save(next)
}
