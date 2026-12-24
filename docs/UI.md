# Fyne UI conventions

## Inline values are read-only; editing happens in a modal

Do not place an editable `widget.Entry` directly in a scrolling page or settings
section. On a phone the on-screen keyboard covers the field and the rest of the
page, and a touch that starts on an entry competes with the page scroll gesture.

Instead use a read-only field with a pencil button right beside it:

- The field displays the current value as a disabled (read-only) entry.
- The pencil button opens a dedicated modal titled `Edit <name>` containing
  the editable input and Save/Cancel actions.
- If the value may not be changed in the current state (for example the idle
  timeout while idle-disconnect is off), disable both the field and the pencil
  button.
- The modal is the editing surface. It can use the full dialog width and height,
  so the keyboard never hides the control being edited. The modal input still
  gets the scroll gesture layer (see below) because forms may contain several
  inputs.
- After Save, persist the value and refresh the read-only display/section.
  Do not save on every keystroke in an inline entry.

Use `newValueField` and `showEditValueDialog` from `internal/ui/fields.go` for
this pattern. It is used by Settings, HTTP API settings and the Identity tab.
Existing modal forms (server/service dialogs, keypair dialogs) are already
dedicated editing surfaces and keep their inputs.

## Modals must fit the canvas horizontally - vertical scrolling only

A modal must never require horizontal scrolling or be widened past the canvas
by its content. This is a hard rule for every screen, especially Android
portrait and other compact layouts. Long messages, paths, service names, URLs
and checkbox labels are common causes of a popup wider than a phone screen.

- Wrap all prose with `wrappingLabel` / `wrappingLabelWithStyle`
  (`fyne.TextWrapWord`). Never use a plain `widget.Label` for dynamic or
  potentially long modal text.
- Never put action buttons side by side in a modal. Use a vertical stack so
  every button is below the previous one and spans the available dialog width.
  Text buttons must keep their labels in compact mode - do not replace them
  with blank labels to save space.
- Do not use a long dialog title as the only place for information: Fyne dialog
  titles do not wrap. Use a short title ("Notifications") and put the detailed
  name or context in a wrapping body label.
- `widget.Check` labels do not wrap. Use a short action label ("Mute
  notifications") and put the explanation in a separate wrapping label below
  it.
- Build the body with `newWrapStack` (or `showFormDialog`), not a plain
  `container.NewVBox` containing wrapping labels. Cap the content's minimum
  width with `newMaxWidthContent(body, dialogWidth(win)-dialogContentPadding)`,
  put it in a vertical-only scroll, and size the dialog with
  `fitScrollDialogToCanvas` / `fitDialogToCanvas`. Configure the scroll with
  `container.ScrollVerticalOnly`; horizontal scrolling is not an accepted
  fallback.
- Do not place an `HBox` with buttons, entries, fixed-width widgets or
  unwrapped labels inside a modal body. It pins the modal's minimum width to
  the sum of its children and causes clipping/oversized popups on narrow
  screens.
- Add or extend a responsive test that opens the modal in a narrow window and
  asserts the popup width is at most `dialogWidth(win)` (see the modal tests in
  `internal/ui/responsive_test.go`).

Also never block Fyne's UI goroutine: a modal callback runs on that goroutine,
so code called from a button must not wait for a callback scheduled with
`fyne.Do` (the modal cannot appear and Android eventually kills the frozen
app as unresponsive). Hand slow or callback-driven work to a worker only after
the modal confirms.

## Measure wrapping text after assigning its width

Fyne's stock `container.NewVBox` asks a child for its minimum height before it
knows the final width. A wrapping label then reports a one-line height, grows
after the width is assigned, and the next widget is painted over it. Do not put
wrapping labels in a plain `VBox` inside a scroll.

Use `newWrapStack` instead: it gives each child the real width first, reads the
height at that width, and positions the next child below it. It recalculates
the content height when the width changes and notifies the surrounding scroll.
Wrapping modal bodies use the same stack, measured at the dialog content width.

## Scrolling over inputs

If an editable input must live inside a scroll (modal forms), wrap it with
`newScrollInput`. Its transparent gesture layer forwards the wheel and vertical
drags to the surrounding scroll, while taps and horizontal text-selection drags
still reach the real entry. Vertical drags over read-only fields, buttons,
checks and labels already reach the scroll directly.

## Android orientation

The Android UI is portrait-only. `GoNativeActivity` declares
`android:screenOrientation="portrait"`, and the application sets
`android.window.PROPERTY_COMPAT_ALLOW_RESTRICTED_RESIZABILITY=true` so Android 16
does not ignore that lock on large screens.

Android 17 (API 37) no longer honours screen-orientation restrictions at all,
including that opt-out. On Android, when the canvas becomes wider than it is
tall, the app therefore shows a full-screen "Rotate your device upright" gate
(`orientationgate.go`) that blocks the unsupported landscape UI and disappears
as soon as the device is rotated back. Keep new screens usable in the compact
portrait layout; do not add a landscape layout.
