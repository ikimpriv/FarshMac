package ui

import (
	"context"
	"fmt"

	"farshmac/internal/fsops"
	"farshmac/internal/yamldata"
)

func (a *App) yamlDataMenu() {
	d := a.Doc
	if d == nil || !d.Edit {
		return
	}
	if d.ReadOnly {
		a.Status = "Read-only mode (⌘L to unlock)"
		return
	}
	if d.Rect && d.Anchor >= 0 {
		a.Status = "Select continuous text for data transformations"
		return
	}
	text, cursor := d.Text, d.Cursor
	lo, hi := d.Bounds()
	a.documentDataTask("Reading YAML value", d, text, func(ctx context.Context) (func(), error) {
		target, err := yamldata.Locate(ctx, text, cursor, lo, hi)
		if err != nil {
			return nil, err
		}
		actions := target.Actions(ctx)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(actions) == 0 {
			return nil, fmt.Errorf("no data transformations available for this value")
		}
		labels := make([]string, len(actions))
		for i, action := range actions {
			labels[i] = string(action)
		}
		return func() {
			a.choose("YAML data · "+target.Label, labels, func(i int) {
				action := actions[i]
				a.documentDataTask(string(action), d, text, func(ctx context.Context) (func(), error) {
					start, end, replacement, err := target.Apply(ctx, text, action)
					if err != nil {
						return nil, err
					}
					return func() {
						d.Replace(start, end, replacement)
						d.Cursor = start
						d.modified()
						a.Status = string(action) + " · ⌘Z to undo"
					}, nil
				})
			})
		}, nil
	})
}

// Capture only immutable text on the UI queue. The worker must not read or
// modify App/Document fields; stale results cannot overwrite later edits.
func (a *App) documentDataTask(label string, d *Document, snapshot string, work func(context.Context) (func(), error)) {
	apply := func(fn func(), err error) {
		if a.Doc != d || d.Text != snapshot || d.ReadOnly {
			a.Status = "Document changed; open the data menu again"
			return
		}
		if err != nil {
			a.confirm(label, err.Error(), []string{"OK"}, func(int) {})
			return
		}
		if fn != nil {
			fn()
		}
		a.dirty = true
	}
	if !a.Async {
		fn, err := work(context.Background())
		apply(fn, err)
		return
	}
	a.backgroundTask(label, func(o *fsops.Operation) (func(), func(), error) {
		fn, err := work(o.Context())
		return func() { apply(fn, err) }, nil, nil
	})
	if a.task != nil {
		a.task.cancelStatus = "Data transformation cancelled"
	}
}
