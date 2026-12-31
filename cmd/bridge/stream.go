package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

type prompt struct {
	Account, ReviewAccount, Effort, ReviewEffort            string
	main, review                                            account
	Reviewer, ReviewModel                                   string
	Reworks                                                 int
	Write                                                   bool
	Source, ProjectSource, ID, Revision, Model, Text, Image string
	Before                                                  int64
	Job                                                     string
}

func (s source) models(w http.ResponseWriter, r *http.Request) {
	if s.Label == "Claude Code" {
		json.NewEncoder(w).Encode([]string{"sonnet", "opus", "haiku"})
		return
	}
	if s.Pattern != "" {
		http.Error(w, "仅浏览", 403)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	c, err := connect(ctx, s.Root)
	if err == nil {
		defer c.close()
		names, err := c.models()
		if err == nil {
			json.NewEncoder(w).Encode(names)
			return
		}
	}
	http.Error(w, "模型列表不可用", 502)
}

var modelName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,120}$")

func validImage(image string) bool {
	if image == "" {
		return true
	}
	header, data, _ := strings.Cut(image, ",")
	buf, err := base64.StdEncoding.DecodeString(data)
	typ := http.DetectContentType(buf)
	return err == nil && len(buf) <= 4<<20 && (typ == "image/jpeg" || typ == "image/png") && header == "data:"+typ+";base64"
}

func (s source) send(w http.ResponseWriter, r *http.Request, e entry, q prompt, b *bridge) {
	if !validImage(q.Image) || len(q.Text) > 65536 || q.Model != "" && !modelName.MatchString(q.Model) {
		http.Error(w, "请检查图片、模型或消息长度", 400)
		return
	}
	if strings.TrimSpace(q.Text) == "" {
		if q.Image == "" {
			http.Error(w, "消息为空", 400)
			return
		}
		q.Text = "请描述这张图片"
	}
	if q.ProjectSource != "" {
		if st, err := os.Stat(e.Cwd); err != nil || !st.IsDir() {
			http.Error(w, "项目目录不可用", 400)
			return
		}
		e = entry{thread: thread{Cwd: e.Cwd}}
	} else {
		current, err := e.page(s, 0)
		if err != nil || q.Revision == "" || current["revision"] != q.Revision {
			http.Error(w, "对话已更新，请先刷新", 409)
			return
		}
	}
	if r.URL.Path == "/bridge/start" {
		b.start(w, s.generate, e, q)
		return
	}
	stream := r.URL.Path == "/bridge/stream"
	enc := json.NewEncoder(w)
	flush := http.NewResponseController(w)
	if stream {
		w.Header().Set("Content-Type", "application/x-ndjson")
		flush.Flush()
	}
	emit := func(delta string) {
		if stream {
			enc.Encode(params{"delta": delta})
			flush.Flush()
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	page := s.generate(ctx, e, q, emit)
	if page != nil {
		if stream {
			enc.Encode(params{"conversation": page})
		} else {
			enc.Encode(page)
		}
		return
	}
	msg := "未确认回复，请刷新列表后查看"
	if stream {
		enc.Encode(params{"error": msg})
	} else {
		http.Error(w, msg, 502)
	}
}
func (s source) generate(ctx context.Context, e entry, q prompt, emit func(string)) params {
	var err error
	if s.Label == "Claude Code" {
		err = e.askClaude(ctx, q, emit)
	} else {
		var c *rpc
		c, err = connect(ctx, s.Root, q.main)
		if err == nil {
			defer c.close()
			err = c.ask(&e, q, emit)
		}
	}
	if err == nil {
		for attempt := 0; attempt < 6 && ctx.Err() == nil; attempt++ {
			if e.path == "" {
				entries, _ := s.list(ctx)
				for _, candidate := range entries {
					if e.ID != "" && candidate.ID == e.ID || e.session != "" && candidate.session == e.session {
						e = candidate
						break
					}
				}
			}
			if e.path != "" {
				page, readErr := e.page(s, 0)
				if readErr == nil && page["revision"] != nil && page["revision"] != q.Revision {
					return page
				}
			}
			time.Sleep(150 * time.Millisecond)
		}
	}
	return nil
}
