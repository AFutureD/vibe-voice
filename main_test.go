package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestView(t *testing.T) {
	a := newApp()
	tt := ui.NewTester(a.view, 960, 680)
	t.Cleanup(tt.Close)

	if !tt.HasText("Xiaomi Remote") {
		t.Fatalf("expected title in texts, got %q", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}
