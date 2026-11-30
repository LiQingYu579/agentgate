package auth

import (
	"strings"
	"testing"
	"time"
)

func TestPassword(t *testing.T) {
	h, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$") {
		t.Fatalf("格式不对: %s", h)
	}
	if !CheckPassword("correct horse", h) {
		t.Fatal("正确密码应该通过")
	}
	if CheckPassword("wrong", h) {
		t.Fatal("错误密码不应该通过")
	}
	h2, _ := HashPassword("correct horse")
	if h == h2 {
		t.Fatal("同一密码两次哈希应该不同（盐是随机的）")
	}
}

func TestCheckPasswordRejectsGarbage(t *testing.T) {
	for _, s := range []string{"", "plain", "$argon2id$v=19$m=999999999,t=1,p=1$AAAA$AAAA"} {
		if CheckPassword("x", s) {
			t.Fatalf("不合法的哈希不应该通过: %q", s)
		}
	}
}

func TestLimiter(t *testing.T) {
	now := time.Unix(1000, 0)
	l := NewLimiter(3, time.Minute)
	l.now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		if !l.Allow("ip") {
			t.Fatalf("第 %d 次应该允许", i+1)
		}
		l.Fail("ip")
	}
	if l.Allow("ip") {
		t.Fatal("失败 3 次后应该拒绝")
	}
	if !l.Allow("other") {
		t.Fatal("别的来源不受影响")
	}
	now = now.Add(2 * time.Minute)
	if !l.Allow("ip") {
		t.Fatal("时间窗口过后应该恢复")
	}
	l.Fail("ip")
	l.Reset("ip")
	if !l.Allow("ip") {
		t.Fatal("Reset 后应该允许")
	}
}
