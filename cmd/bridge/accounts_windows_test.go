package main

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAccountIsolation(t *testing.T) {
	b := bridge{file: filepath.Join(t.TempDir(), "state.json")}
	send := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		b.accounts(w, httptest.NewRequest("POST", "http://127.0.0.1:41818/bridge/accounts", strings.NewReader(body)))
		return w
	}
	w := send(`{"add":{"name":"test","protocol":"responses","endpoint":"https://example.org/v1","models":["alpha"]},"key":"unit-test-only"}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), "Sealed") || strings.Contains(w.Body.String(), "unit-test-only") {
		t.Fatal("unexpected response")
	}
	data, err := os.ReadFile(b.file)
	if err != nil || bytes.Contains(data, []byte("unit-test-only")) {
		t.Fatal("storage error")
	}
	a := b.state.Accounts[0]
	key, err := protect(a.Sealed, true)
	if err != nil || string(key) != "unit-test-only" {
		t.Fatal("decryption error")
	}
	q := prompt{Account: a.ID, Source: "desktop", Model: "alpha"}
	if !b.configure(&q) {
		t.Fatal("rejected valid account")
	}
	q.Source = "claude"
	if b.configure(&q) {
		t.Fatal("incompatible protocol")
	}
	q.Source = "desktop"
	send(`{"remove":"` + a.ID + `"}`)
	if b.configure(&q) {
		t.Fatal("deleted account")
	}
}
