package server

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/LiQingYu579/agentgate/internal/attention"
	"github.com/LiQingYu579/agentgate/internal/term"
)

type pushClientStub struct {
	requests []*http.Request
	bodies   [][]byte
	status   int
}

func (f *pushClientStub) Do(r *http.Request) (*http.Response, error) {
	f.requests = append(f.requests, r.Clone(r.Context()))
	body, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	f.bodies = append(f.bodies, body)
	return &http.Response{StatusCode: f.status, Body: io.NopCloser(strings.NewReader(""))}, err
}

func TestPushSubscriptionEncryptionAndLifecycle(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if err := e.srv.ConfigurePush(ctx, "qa@example.com"); err != nil {
		t.Fatal(err)
	}
	firstPublic := e.srv.push.public
	if err := e.srv.ConfigurePush(ctx, "qa@example.com"); err != nil || e.srv.push.public != firstPublic {
		t.Fatal("VAPID key changed after loading the stored identity")
	}
	if code, _ := e.do(t, "GET", "/api/push/config", nil, false); code != 401 {
		t.Fatalf("anonymous push config: %d", code)
	}
	token := e.srv.NewSetupToken()
	if code, _ := e.do(t, "POST", "/api/setup", map[string]any{"token": token, "username": "qa", "password": "fixture-password"}, true); code != 200 {
		t.Fatalf("QA setup: %d", code)
	}
	if code, _ := e.do(t, "PUT", "/api/push/device", map[string]string{"endpoint": "http://127.0.0.1:8080"}, true); code != 400 {
		t.Fatalf("unrecognized endpoint: %d", code)
	}
	receiver, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := bytes.Repeat([]byte{42}, 16)
	reg := func(endpoint string) {
		t.Helper()
		body := map[string]any{"endpoint": endpoint, "keys": map[string]string{
			"p256dh": base64.RawURLEncoding.EncodeToString(receiver.PublicKey().Bytes()),
			"auth":   base64.RawURLEncoding.EncodeToString(auth),
		}}
		if code, _ := e.do(t, "PUT", "/api/push/device", body, true); code != 200 {
			t.Fatalf("register: %d", code)
		}
	}
	endpoint := "https://web.push.apple.com/fake-endpoint"
	reg(endpoint)
	reg(endpoint)
	if code, body := e.do(t, "POST", "/api/push/device", map[string]string{"endpoint": endpoint}, true); code != 200 || body["active"] != true {
		t.Fatalf("registered device status: %d %v", code, body)
	}
	devices, err := e.store.PushDevices(ctx, 1)
	if len(devices) != 1 || err != nil || bytes.Contains(devices[0].Sealed, []byte(endpoint)) {
		t.Fatalf("expected one encrypted subscription, got %d (%v)", len(devices), err)
	}
	if other, err := e.store.PushDevices(ctx, 2); len(other) != 0 || err != nil {
		t.Fatal("another user's subscription was exposed")
	}
	carrier := &pushClientStub{status: http.StatusCreated}
	e.srv.push.client = carrier
	nativeUpdates := make(chan func([]attention.Item), 1)
	closed := make(chan struct{})
	_, err = e.srv.terms.Open(ctx, term.OpenRequest{
		Owner: 1, HostID: 1, Name: "qa", Viewer: "test", Cols: 80, Rows: 24,
		Start: func(context.Context, int, int) (*term.Remote, error) {
			return &term.Remote{Stdout: bytes.NewReader(nil), Wait: func() (int, bool) { <-closed; return 0, true },
				Close: func() { close(closed) }}, nil
		},
		Observe:       func(ctx context.Context, update func([]attention.Item)) { nativeUpdates <- update; <-ctx.Done() },
		NotifyWaiting: func(item term.WaitingItem) { e.srv.enqueuePush(1, item) },
	})
	if err != nil {
		t.Fatal(err)
	}
	var update func([]attention.Item)
	select {
	case update = <-nativeUpdates:
	case <-time.After(2 * time.Second):
		t.Fatal("observer did not start")
	}
	update([]attention.Item{{Pane: "%0", Kind: "permission", Since: time.Now()}})
	var pending pendingPush
	select {
	case pending = <-e.srv.push.queue:
	case <-time.After(2 * time.Second):
		t.Fatal("new wait did not reach the push delivery queue")
	}
	topic := endpointID("1/qa/%0")[:24]
	payload, _ := json.Marshal(map[string]string{"target": "/#/term/1/qa?from=attention", "tag": topic})
	e.srv.deliverPush(ctx, pending)
	update(nil)
	e.srv.deliverPush(ctx, pending) // The same notification is stale once the user answers.
	e.srv.sendPushDevice(ctx, devices[0], payload, topic)
	if len(carrier.requests) != 2 {
		t.Fatalf("carrier requests: %d", len(carrier.requests))
	}
	headers := carrier.requests[0].Header
	if headers.Get("Content-Encoding") != "aes128gcm" || headers.Get("TTL") != "120" ||
		!strings.HasPrefix(headers.Get("Authorization"), "vapid t=") ||
		headers.Get("Authorization") != carrier.requests[1].Header.Get("Authorization") {
		t.Fatal("encryption, delivery TTL, or VAPID reuse was incorrect")
	}
	if got := decryptPush(t, receiver, auth, carrier.bodies[0]); !bytes.Equal(got, payload) {
		t.Fatalf("the recipient could not recover the notification payload: %q", got)
	}
	carrier.status = http.StatusGone
	e.srv.sendPushDevice(ctx, devices[0], payload, topic)
	if expired, _ := e.store.PushDevices(ctx, 1); len(expired) != 0 {
		t.Fatal("410 response did not expire the subscription")
	}
	reg(endpoint)
	if code, _ := e.do(t, "DELETE", "/api/push/device", map[string]string{"endpoint": endpoint}, true); code != 200 {
		t.Fatalf("revoke: %d", code)
	}
	if left, _ := e.store.PushDevices(ctx, 1); len(left) != 0 {
		t.Fatal("revoke left a live subscription")
	}
	reg(endpoint)
	if code, _ := e.do(t, "POST", "/api/logout", nil, true); code != 200 {
		t.Fatalf("logout: %d", code)
	}
	if left, _ := e.store.PushDevices(ctx, 1); len(left) != 0 {
		t.Fatal("logout left a live subscription")
	}
}

// Decrypt independently as the browser would, using the receiver key and RFC 8291 labels.
func decryptPush(t *testing.T, receiver *ecdh.PrivateKey, auth, body []byte) []byte {
	t.Helper()
	if len(body) < 21 || len(body) <= 21+int(body[20]) {
		t.Fatal("invalid encrypted body")
	}
	salt, public := body[:16], body[21:21+int(body[20])]
	sender, err := ecdh.P256().NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := receiver.ECDH(sender)
	if err != nil {
		t.Fatal(err)
	}
	info := "WebPush: info\x00" + string(receiver.PublicKey().Bytes()) + string(public)
	ikm, err := hkdf.Key(sha256.New, shared, auth, info, 32)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, body[21+len(public):], nil)
	if err != nil {
		t.Fatal(err)
	}
	plain = bytes.TrimRight(plain, "\x00")
	if len(plain) == 0 || plain[len(plain)-1] != 2 {
		t.Fatal("missing final record delimiter")
	}
	return plain[:len(plain)-1]
}
