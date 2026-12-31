package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

func chatReview(ctx context.Context, endpoint, key, model, system, input string) verdict {
	body, err := json.Marshal(params{"model": model, "stream": false, "messages": []params{{"role": "system", "content": system}, {"role": "user", "content": input}}})
	if err != nil {
		return verdict{"blocked", "无法准备评审内容"}
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(endpoint, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return verdict{"blocked", "请检查评审接口地址"}
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 4 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return verdict{"blocked", "评审服务连接失败或超时"}
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return verdict{"blocked", fmt.Sprintf("评审请求失败（HTTP %d），请检查账号、模型和额度", res.StatusCode)}
	}
	var data struct {
		Choices []struct {
			Message struct{ Content string }
			Finish  string `json:"finish_reason"`
		}
	}
	if json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&data) == nil && len(data.Choices) == 1 && data.Choices[0].Finish == "stop" {
		text := strings.TrimSpace(data.Choices[0].Message.Content)
		if strings.HasPrefix(text, "\x60\x60\x60json") && strings.HasSuffix(text, "\x60\x60\x60") {
			text = text[7 : len(text)-3]
		}
		v := parseVerdict(text)
		if v.Decision == "pass" || v.Decision == "revise" || v.Decision == "blocked" {
			return v
		}
	}
	return verdict{"blocked", "评审结果不完整或格式异常"}
}
