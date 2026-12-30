package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHistoryBoundary(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "log.jsonl")
	const mb = 1 << 20
	message := `{"message":{"role":"user","content":[{"type":"text","text":"first"},{"type":"image","data":"` + strings.Repeat("x", 2*mb) + `"}]}}`
	data := message + "\n" + strings.Repeat(" ", 15*mb-50) + "\n" + `{"message":{"role":"assistant","content":"last"}}` + "\n"
	if err := os.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	s := source{Root: root, Pattern: "*.jsonl"}
	e := entry{path: file}
	var before int64
	for _, want := range []string{"last", "first"} {
		page, err := e.page(s, before)
		if err != nil {
			t.Fatal(err)
		}
		messages := page["messages"].([]params)
		if len(messages) != 1 || messages[0]["text"] != want {
			t.Fatalf("expected only %s", want)
		}
		before = page["before"].(int64)
	}
	if before != 0 {
		t.Fatal("expected end of history")
	}
}
func TestHistoryImage(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "photo.jsonl")
	const image = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII="
	data := "{}\n" + `{"message":{"role":"user","content":[{"type":"image","url":"` + image + `"}]}}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	e := entry{path: path}
	s := source{Root: root, Pattern: "*.jsonl"}
	page, err := e.page(s, 0)
	if err != nil {
		t.Fatal(err)
	}
	messages := page["messages"].([]params)
	if len(messages) != 1 {
		t.Fatal("expected attachment")
	}
	pictures := e.images(s, messages[0]["offset"].(int64))
	if len(pictures) != 1 || pictures[0] != image {
		t.Fatal("attachment mismatch")
	}
}
