package ui

import (
	"context"
	"strings"
	"testing"

	"farshmac/internal/yamldata"
)

func dataAction(t *testing.T, a *App, action yamldata.Action) {
	t.Helper()
	a.key(Message{Key: "Enter", Alt: true})
	if a.Async {
		waitWork(t, a)
	}
	if a.Form == nil {
		t.Fatal("data menu missing", a.Status)
	}
	for i, label := range a.Form.Choice {
		if label == string(action) {
			a.Form.Focus = i
			a.key(Message{Key: "Enter"})
			if a.Async {
				waitWork(t, a)
			}
			return
		}
	}
	t.Fatal("action missing", action, a.Form)
}

func TestYAMLDataMenuUndoAndArrays(t *testing.T) {
	for _, async := range []bool{false, true} {
		a := textApp(t, "names: [\"one\",\"two\"]\nother: unchanged\n", true)
		a.Async = async
		d, before := a.Doc, a.Doc.Text
		dataAction(t, a, yamldata.BlockArray)
		if !d.Dirty || !strings.Contains(d.Text, "- \"one\"") || a.Form != nil {
			t.Fatal(d.Text, a.Form)
		}
		a.key(Message{Key: "z", Meta: true})
		if d.Text != before || d.Dirty {
			t.Fatal("not a single undoable edit", d.Text)
		}
		a.key(Message{Key: "z", Meta: true, Shift: true})
		d.Cursor = 0
		dataAction(t, a, yamldata.FlowArray)
		if !strings.Contains(d.Text, `["one","two"]`) {
			t.Fatal(d.Text)
		}
	}
}

func TestYAMLDataMenuReadOnlyErrorsAndCancel(t *testing.T) {
	a := textApp(t, "template: 'not base64!'\n", true)
	d, before := a.Doc, a.Doc.Text
	d.ReadOnly = true
	a.key(Message{Key: "Enter", Alt: true})
	if a.Form != nil || d.Text != before {
		t.Fatal("read-only edit offered")
	}
	d.ReadOnly = false
	dataAction(t, a, yamldata.Decode64)
	if a.Form == nil || !strings.Contains(a.Form.Message, "invalid Base64") || d.Text != before || d.Dirty {
		t.Fatal("bad data changed document", a.Form)
	}
	a.key(Message{Key: "Escape"})
	a.key(Message{Key: "Enter", Alt: true})
	a.key(Message{Key: "Escape"})
	if d.Text != before || a.Form != nil {
		t.Fatal("menu cancel changed text")
	}
	a.Async = true
	entered := make(chan struct{})
	a.documentDataTask("Slow data transformation", d, before, func(ctx context.Context) (func(), error) {
		close(entered)
		<-ctx.Done()
		return func() { d.Insert("must not apply") }, nil
	})
	<-entered
	a.key(Message{Key: "Escape"})
	waitWork(t, a)
	if d.Text != before || a.Doc != d || a.Form != nil {
		t.Fatal("cancelled task applied")
	}
}

func TestYAMLDataTaskRejectsStaleSnapshot(t *testing.T) {
	a := textApp(t, "template: test\n", true)
	a.Async = true
	d, snapshot := a.Doc, a.Doc.Text
	a.documentDataTask("Data", d, snapshot, func(context.Context) (func(), error) {
		return func() { d.Insert("stale") }, nil
	})
	d.Insert("new")
	waitWork(t, a)
	if strings.Contains(d.Text, "stale") || !strings.Contains(a.Status, "Document changed") {
		t.Fatal(d.Text, a.Status)
	}
}
