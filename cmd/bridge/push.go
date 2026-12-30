package main

import (
	"encoding/json"
	"github.com/LiQingYu579/agentgate/internal/server"
	webpush "github.com/SherClockHolmes/webpush-go"
	"net/http"
	"time"
)

func (b *bridge) notifications(w http.ResponseWriter, r *http.Request) {
	if r.Host == "127.0.0.1:41818" {
		http.Error(w, "请在手机上设置通知", 403)
		return
	}
	var q struct {
		Subscription json.RawMessage
		Disable      bool
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&q) != nil {
		http.Error(w, "请求无效", 400)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	next := b.state
	if next.VAPIDPrivate == "" {
		priv, pub, err := webpush.GenerateVAPIDKeys()
		if err != nil {
			http.Error(w, "生成推送密钥失败", 500)
			return
		}
		next.VAPIDPrivate = priv
		next.VAPIDPublic = pub
	}
	if q.Disable {
		next.Subscription = nil
	} else if q.Subscription != nil {
		var sub webpush.Subscription
		if json.Unmarshal(q.Subscription, &sub) != nil || !server.ValidPushSubscription(sub) {
			http.Error(w, "不支持此推送服务", 400)
			return
		}
		next.Subscription = q.Subscription
	}
	if (b.state.VAPIDPrivate == "" || q.Disable || q.Subscription != nil) && b.save(next) != nil {
		http.Error(w, "保存失败", 500)
		return
	}
	json.NewEncoder(w).Encode(params{"key": next.VAPIDPublic, "enabled": next.Subscription != nil})
}
func (b *bridge) push(message string) {
	b.mu.Lock()
	s := b.state
	b.mu.Unlock()
	var sub webpush.Subscription
	if time.Now().After(s.Expires) || json.Unmarshal(s.Subscription, &sub) != nil || !server.ValidPushSubscription(sub) {
		return
	}
	client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := webpush.SendNotification([]byte(message), &sub, &webpush.Options{HTTPClient: client, Subscriber: "https://github.com/LiQingYu579/agentgate", VAPIDPublicKey: s.VAPIDPublic, VAPIDPrivateKey: s.VAPIDPrivate, TTL: 180})
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 || resp.StatusCode == 410 {
		b.mu.Lock()
		defer b.mu.Unlock()
		if string(b.state.Subscription) == string(s.Subscription) {
			next := b.state
			next.Subscription = nil
			b.save(next)
		}
	}
}
