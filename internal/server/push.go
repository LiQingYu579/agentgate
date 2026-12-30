package server

import (
	"context"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/LiQingYu579/agentgate/internal/store"
	"github.com/LiQingYu579/agentgate/internal/term"
	"github.com/LiQingYu579/agentgate/internal/vault"
	webpush "github.com/SherClockHolmes/webpush-go"
)

const pushDeviceLimit = 8
const pushTTL = 120

type pendingPush struct {
	owner   int64
	waiting term.WaitingItem
}

type cachedAuthorization struct {
	value string
	until time.Time
}

type pushService struct {
	public, private, subject string
	queue                    chan pendingPush
	client                   webpush.HTTPClient
	auth                     map[string]cachedAuthorization // only accessed by the delivery loop
}

// ConfigurePush is called before accepting requests, with a trusted public HTTPS origin.
func (s *Server) ConfigurePush(ctx context.Context, subject string) error {
	public, sealed, err := s.store.PushIdentity(ctx)
	if errors.Is(err, store.ErrNotFound) {
		private, key, e := webpush.GenerateVAPIDKeys()
		if e != nil {
			return e
		}
		secret, e := s.vault.Seal([]byte(private), []byte(vault.PushKeyAAD))
		if e != nil {
			return e
		}
		if e = s.store.PutPushIdentity(ctx, key, secret); e != nil {
			return e
		}
		public, sealed, err = s.store.PushIdentity(ctx)
	}
	if err != nil {
		return err
	}
	private, err := s.vault.Open(sealed, []byte(vault.PushKeyAAD))
	if err != nil {
		return err
	}
	s.push = &pushService{public: public, private: string(private), subject: subject, queue: make(chan pendingPush, 64),
		client: &http.Client{Timeout: 8 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		auth: map[string]cachedAuthorization{},
	}
	return nil
}

func endpointID(endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint))
	return hex.EncodeToString(sum[:])
}

func subscriptionAAD(id string) []byte { return []byte("agentgate:push-subscription:" + id) }

func recognizedPushEndpoint(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Path == "" || u.Fragment != "" || len(endpoint) > 2048 {
		return false
	}
	name := strings.ToLower(u.Hostname())
	return strings.HasSuffix(name, ".push.apple.com") || name == "fcm.googleapis.com" || name == "updates.push.services.mozilla.com"
}

// ValidPushSubscription validates the endpoint and browser-provided keys.
func ValidPushSubscription(sub webpush.Subscription) bool { return validPushSubscription(sub) }
func validPushSubscription(sub webpush.Subscription) bool {
	if !recognizedPushEndpoint(sub.Endpoint) || len(sub.Keys.Auth) > 32 || len(sub.Keys.P256dh) > 100 {
		return false
	}
	auth, e1 := base64.RawURLEncoding.DecodeString(strings.TrimRight(sub.Keys.Auth, "="))
	pub, e2 := base64.RawURLEncoding.DecodeString(strings.TrimRight(sub.Keys.P256dh, "="))
	if e1 != nil || e2 != nil || len(auth) != 16 {
		return false
	}
	_, err := ecdh.P256().NewPublicKey(pub)
	return err == nil
}

func (s *Server) handlePushConfig(w http.ResponseWriter, _ *http.Request, _ *store.User) {
	if s.push == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "public_key": s.push.public})
}

func (s *Server) handlePushDevice(w http.ResponseWriter, r *http.Request, _ *store.User) {
	if s.push == nil {
		writeErr(w, http.StatusServiceUnavailable, "当前入口尚未启用通知")
		return
	}
	var sub webpush.Subscription
	if !readJSON(w, r, &sub) {
		return
	}
	if !recognizedPushEndpoint(sub.Endpoint) {
		writeErr(w, http.StatusBadRequest, "浏览器推送地址无效")
		return
	}
	id := endpointID(sub.Endpoint)
	c, _ := r.Cookie(cookieName) // requireUser 已验证 Cookie
	token := hashToken(c.Value)
	var err error
	switch r.Method {
	case http.MethodPut:
		if !validPushSubscription(sub) {
			writeErr(w, http.StatusBadRequest, "浏览器订阅密钥无效")
			return
		}
		body, _ := json.Marshal(sub)
		sealed, e := s.vault.Seal(body, subscriptionAAD(id))
		if e != nil {
			s.internalError(w, e)
			return
		}
		err = s.store.PutPushDevice(r.Context(), token, store.PushDevice{ID: id, Sealed: sealed}, pushDeviceLimit)
		if errors.Is(err, store.ErrPushLimit) {
			writeErr(w, http.StatusConflict, "当前账号的通知设备已满，请先关闭旧设备的通知")
			return
		}
	case http.MethodDelete:
		err = s.store.DeletePushDevice(r.Context(), token, id)
	case http.MethodPost:
		var active bool
		active, err = s.store.HasPushDevice(r.Context(), token, id)
		if err == nil {
			writeJSON(w, http.StatusOK, map[string]bool{"active": active})
			return
		}
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *Server) enqueuePush(owner int64, item term.WaitingItem) {
	if s.push != nil {
		select {
		case s.push.queue <- pendingPush{owner: owner, waiting: item}:
		default:
			s.log.Print("通知队列已满，待处理项仍会显示在首页")
		}
	}
}

func (s *Server) RunPush(ctx context.Context) {
	if s.push == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case pending := <-s.push.queue:
			s.deliverPush(ctx, pending)
		}
	}
}

func (s *Server) deliverPush(ctx context.Context, pending pendingPush) {
	item := pending.waiting
	if time.Since(item.Since) > pushTTL*time.Second || !s.terms.StillWaiting(pending.owner, item) {
		return
	}
	devices, err := s.store.PushDevices(ctx, pending.owner)
	if err != nil {
		s.log.Print("读取通知设备失败")
		return
	}
	target := fmt.Sprintf("/#/term/%d/%s?from=attention", item.HostID, item.Session)
	if item.TaskID > 0 {
		target += fmt.Sprintf("&task=%d&role=%s", item.TaskID, item.Role)
	}
	topic := endpointID(fmt.Sprintf("%d/%s/%s", item.HostID, item.Session, item.Pane))[:24]
	payload, _ := json.Marshal(map[string]string{"target": target, "tag": topic})
	for _, device := range devices {
		if ctx.Err() != nil || !s.terms.StillWaiting(pending.owner, item) {
			return
		}
		s.sendPushDevice(ctx, device, payload, topic)
	}
}

func (s *Server) sendPushDevice(ctx context.Context, device store.PushDevice, payload []byte, topic string) {
	body, err := s.vault.Open(device.Sealed, subscriptionAAD(device.ID))
	if err != nil {
		s.log.Print("无法解密通知设备")
		return
	}
	var sub webpush.Subscription
	if json.Unmarshal(body, &sub) != nil || !validPushSubscription(sub) || endpointID(sub.Endpoint) != device.ID {
		s.log.Print("数据库内的通知设备数据无效")
		return
	}
	p := s.push
	resp, err := webpush.SendNotificationWithContext(ctx, payload, &sub, &webpush.Options{
		Subscriber: p.subject, VAPIDPublicKey: p.public, VAPIDPrivateKey: p.private, HTTPClient: p,
		TTL: pushTTL, Topic: topic, Urgency: webpush.UrgencyHigh,
	})
	if err != nil {
		s.log.Print("通知服务连接失败")
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusNotFound {
		if err := s.store.ExpirePushDevice(ctx, device); err != nil {
			s.log.Print("清理失效通知订阅失败")
		}
	} else if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		s.log.Printf("通知服务返回 HTTP %d", resp.StatusCode)
	}
}

// Reuse a VAPID token for each push-service origin for one hour. Apple
// requires avoiding frequent refreshes when multiple notifications are sent.
func (p *pushService) Do(r *http.Request) (*http.Response, error) {
	if !recognizedPushEndpoint(r.URL.String()) {
		return nil, errors.New("unrecognized push endpoint")
	}
	now := time.Now()
	key := r.URL.Host
	cached := p.auth[key]
	if now.Before(cached.until) {
		r.Header.Set("Authorization", cached.value)
	} else {
		p.auth[key] = cachedAuthorization{value: r.Header.Get("Authorization"), until: now.Add(time.Hour)}
	}
	return p.client.Do(r)
}
