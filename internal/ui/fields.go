//go:build !nogui

package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
)

// valueField is a read-only value with a pencil button beside it. Editing
// never happens inline: the button opens a dedicated modal with a real
// editable input. This keeps the on-screen keyboard from covering a scrolling
// page and keeps a scroll gesture from being swallowed by a focused entry.
type valueField struct {
	entry *widget.Entry
	edit  *widget.Button
}

// newValueField builds a disabled (read-only) entry plus an edit button. When
// allowEdit is false both the entry and the button are disabled.
func (a *App) newValueField(value string, allowEdit bool, onEdit func()) (fyne.CanvasObject, *valueField) {
	entry := widget.NewEntry()
	entry.SetText(value)
	entry.Disable()

	edit := widget.NewButtonWithIcon("", laEditIcon(), func() {
		if allowEdit && onEdit != nil {
			onEdit()
		}
	})
	edit.Importance = widget.LowImportance

	if !allowEdit || onEdit == nil {
		edit.Disable()
	}

	f := &valueField{entry: entry, edit: edit}

	return container.NewBorder(nil, nil, nil, edit, entry), f
}

func (f *valueField) SetValue(value string) {
	if f == nil || f.entry == nil {
		return
	}

	f.entry.SetText(value)
}

// showEditValueDialog opens the dedicated editor for one value. The modal
// title is "Edit <name>"; Save stays disabled while validator rejects the
// current text. onSave runs only with a valid value.
func (a *App) showEditValueDialog(name, initial, hint string, validator fyne.StringValidator, onSave func(string)) {
	e := widget.NewEntry()
	e.SetText(initial)

	if hint != "" {
		e.SetPlaceHolder(hint)
	}

	e.Validator = validator

	item := widget.NewFormItem("", e)
	item.HintText = hint

	showFormDialog(a.win, "Edit "+name, "Save", "Cancel", []*widget.FormItem{item}, func(ok bool) {
		if !ok {
			return
		}

		if validator != nil && validator(e.Text) != nil {
			return
		}

		if onSave != nil {
			onSave(e.Text)
		}
	})
}
