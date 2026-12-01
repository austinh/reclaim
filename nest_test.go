package main

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// Nested items would count the same files twice and make a hardlink with a holder
// outside the scan look fully held, so only the enclosing item may survive.
func TestEmitKeepsOnlyEnclosingItem(t *testing.T) {
	for _, order := range []string{"parent first", "child first"} {
		t.Run(order, func(t *testing.T) {
			dir, _ := filepath.EvalSymlinks(t.TempDir())
			child := filepath.Join(dir, "cache", "inner")
			if err := os.MkdirAll(child, 0o755); err != nil {
				t.Fatal(err)
			}
			f := filepath.Join(child, "blob")
			if err := os.WriteFile(f, make([]byte, 8192), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(f, filepath.Join(dir, "outside-holder")); err != nil {
				t.Fatal(err)
			}
			s := &Scanner{w: newWalker(), ids: map[string]int{}, prio: map[string]int{}, led: &ledger{}}
			m := newModel(s)
			var mu sync.Mutex
			var msgs []tea.Msg
			s.send = func(msg tea.Msg) { mu.Lock(); msgs = append(msgs, msg); mu.Unlock() }
			parent := pathItem(CatCaches, 0, "parent", "", filepath.Join(dir, "cache"), Safe, -1)
			kid := pathItem(CatCaches, 0, "child", "", child, Safe, -1)
			if order == "parent first" {
				s.emit(parent)
				s.walks.Wait()
				s.emit(kid)
			} else {
				s.emit(kid)
				s.walks.Wait()
				s.emit(parent)
			}
			s.walks.Wait()
			bs, pinned := s.w.tr.buckets()
			msgs = append(msgs, scanDoneMsg{buckets: bs, pinned: pinned})
			for _, msg := range msgs {
				m.apply(msg)
			}
			if len(m.items) != 1 || m.items[0].Title != "parent" {
				t.Fatalf("items = %d, want only the parent", len(m.items))
			}
			if len(bs) != 0 {
				t.Errorf("hardlink with an outside holder was bucketed as freeable: %+v", bs)
			}
			if got := m.items[0].pinned; got < 8192 {
				t.Errorf("pinned = %d, want the hardlinked blob", got)
			}
			if got := m.freeOf(m.items); got >= 8192 {
				t.Errorf("freeOf = %d, the blob stays alive through the outside holder", got)
			}
		})
	}
}
