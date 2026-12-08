package attention

import (
	"strings"
	"testing"
	"time"
)

func TestWaitingStatusAndPaneInventory(t *testing.T) {
	tracker := NewTracker()
	now := time.Unix(1000, 0)
	feed := func(lines ...string) {
		for _, line := range lines {
			tracker.Feed(line, now)
		}
	}
	feed("AGP|%1|codex|0|0|1", "AGP|%2|bash|0|1|0", "%end 0 1 1")
	feed(`%output %2 \033]7501;state=blocked:app=codex:kind=permission\007`)
	feed(`%output %1 Ordinary text: state=blocked:app=codex`)
	if got := tracker.Items(); len(got) != 0 {
		t.Fatalf("unexpected waiting signal: %v", got)
	}
	feed(`%output %1 \033]75`, `%extended-output %1 0 : 01;state=blocked:app=codex:kind=question\033`, `%output %1 \134`)
	items := tracker.Items()
	if len(items) != 1 || items[0] != (Item{Pane: "%1", Window: 0, Index: 1, Kind: "question", Since: now}) {
		t.Fatalf("split prompt was lost: %v", items)
	}
	now = now.Add(time.Second)
	feed(`%output %1 \033]7501;state=blocked:app=codex:kind=question\007`)
	if !tracker.Items()[0].Since.Equal(now.Add(-time.Second)) {
		t.Fatal("duplicate prompt moved the original timestamp")
	}
	feed(`%output %1 \033]7501;state=blocked:app=codex:kind=permission:id=startup/trust\007`)
	feed(`%output %1 \033]7501;state=clear:id=startup/trust\007`)
	if items := tracker.Items(); len(items) != 1 || items[0].Kind != "question" {
		t.Fatalf("clearing a scoped prompt cleared the main status: %v", items)
	}
	feed(`%output %1 \033]7501;state=working:app=codex\007`)
	if len(tracker.Items()) != 0 {
		t.Fatal("working must clear the reminder")
	}
	feed(`%output %1 \033]7501;state=blocked:app=codex:kind=auth\007`)
	feed("AGP|%1|bash|0|0|1", "%end 0 1 1")
	if len(tracker.Items()) != 0 {
		t.Fatal("a pane that returned to a shell still has a reminder")
	}
}

func TestMalformedSequencesDoNotBlockFollowingStatus(t *testing.T) {
	tracker := NewTracker()
	now := time.Unix(1000, 0)
	tracker.Feed("AGP|%0|codex|0|0|0", now)
	tracker.Feed("%end 0 1 1", now)
	tracker.Feed(`%output %0 \033]7501;`+strings.Repeat("x", maxStatusBytes+1), now)
	tracker.Feed(`%output %0 \033]7501;state=blocked:app=other:kind=auth\007`, now)
	if len(tracker.Items()) != 0 {
		t.Fatal("unexpected item from malformed data")
	}
	tracker.Feed(`%output %0 \033]7501;state=blocked:app=codex:kind=permission\007`, now)
	if len(tracker.Items()) != 1 {
		t.Fatal("malformed data blocked a subsequent valid frame")
	}
	tracker.Feed("AGP|%3|bash|0|0|0", now)
	tracker.Feed("%end 0 1 1", now)
	if len(tracker.Items()) != 0 {
		t.Fatal("deleted pane still has a reminder")
	}
}
