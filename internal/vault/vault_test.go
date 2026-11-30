package vault

import (
	"bytes"
	"testing"
)

func newTestVault(t *testing.T) *Vault {
	t.Helper()
	s, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	k, err := ParseKey(s)
	if err != nil {
		t.Fatal(err)
	}
	v, err := New(k)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestRoundTrip(t *testing.T) {
	v := newTestVault(t)
	sealed, err := v.Seal([]byte("secret-pass"), []byte("host:1"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("secret-pass")) {
		t.Fatal("密文里不应该出现明文")
	}
	got, err := v.Open(sealed, []byte("host:1"))
	if err != nil || string(got) != "secret-pass" {
		t.Fatalf("解密结果不对: %q %v", got, err)
	}
}

func TestWrongRowFails(t *testing.T) {
	v := newTestVault(t)
	sealed, _ := v.Seal([]byte("secret"), []byte("host:1"))
	if _, err := v.Open(sealed, []byte("host:2")); err == nil {
		t.Fatal("密文挪到别的行，应该解不开")
	}
}

func TestWrongKeyFails(t *testing.T) {
	a, b := newTestVault(t), newTestVault(t)
	sealed, _ := a.Seal([]byte("secret"), nil)
	if _, err := b.Open(sealed, nil); err == nil {
		t.Fatal("换了主密钥应该解不开")
	}
}

func TestTamperFails(t *testing.T) {
	v := newTestVault(t)
	sealed, _ := v.Seal([]byte("secret"), nil)
	sealed[len(sealed)-1] ^= 1
	if _, err := v.Open(sealed, nil); err == nil {
		t.Fatal("被改过的密文应该解不开")
	}
}

func TestParseKeyRejectsShort(t *testing.T) {
	if _, err := ParseKey("c2hvcnQ="); err == nil {
		t.Fatal("太短的主密钥应该被拒绝")
	}
}
