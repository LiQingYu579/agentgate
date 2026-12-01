package term

import (
	"bytes"
	"testing"
)

func TestRingSince(t *testing.T) {
	r := newRing(10)
	r.write([]byte("hello"))
	r.write([]byte("world"))
	if r.end() != 10 {
		t.Fatalf("end 应该是 10，得到 %d", r.end())
	}
	got, ok := r.since(5)
	if !ok || string(got) != "world" {
		t.Fatalf("since(5) = %q %v", got, ok)
	}
	got, ok = r.since(10)
	if !ok || len(got) != 0 {
		t.Fatal("since(end) 应该返回空，表示已经是最新")
	}
	if _, ok := r.since(11); ok {
		t.Fatal("比现有内容还新的偏移应该返回 ok=false")
	}
}

func TestRingTrim(t *testing.T) {
	r := newRing(10)
	r.write(bytes.Repeat([]byte("a"), 10))
	r.write(bytes.Repeat([]byte("b"), 6)) // 共 16 > 15，触发裁剪，只留最后 10 字节
	if r.start != 6 || r.end() != 16 || len(r.data) != 10 {
		t.Fatalf("裁剪后 start=%d end=%d len=%d", r.start, r.end(), len(r.data))
	}
	if _, ok := r.since(3); ok {
		t.Fatal("被裁掉的偏移应该返回 ok=false")
	}
	got, ok := r.since(10)
	if !ok || string(got) != "bbbbbb" {
		t.Fatalf("since(10) = %q %v", got, ok)
	}
	if string(r.all()) != "aaaabbbbbb" {
		t.Fatalf("all() = %q", r.all())
	}
}
