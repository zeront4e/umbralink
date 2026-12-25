# Notifications

`internal/notify` is the client notification core: it shows a native OS
notification with a custom **title**, **message**, **icon** (PNG) and
**sound** (WAV, OGG Vorbis or MP3). It has no Fyne dependency, so both the GUI
and the headless client can use it. Service notifications are wired on top of
it through `internal/servicenotify` and the HTTP API action
`send-service-notification` (see below).

## API

```go
n := notify.New(notify.Options{
    WorkDir: "/path/to/client/data/notifications", // optional cache dir
    Logger:  clientLogger,                         // warnings go here
    // DefaultIconPNG overrides the embedded umbralink icon.
})

err := n.Show(notify.Request{
    Title:    "service-a",
    Message:  "The backup finished.",
    IconPNG:  pngBytes,    // optional; nil = umbralink default icon
    Sound:    soundBytes,  // optional; nil = platform default sound
    ClickURL: "https://example.com/status", // optional; opened on activation
})
```

Request semantics:

- `Title` is required, trimmed, at most 200 characters.
- `Message` is optional, at most 2000 characters.
- `IconPNG` must be a valid PNG, at most 256 KiB, at most 512x512 pixels.
  Nil/empty uses the embedded umbralink icon. Icons are copied to a
  content-addressed (`SHA-256`) cache so the original file can change or
  disappear while the notification is on screen.
- `Sound` must be WAV (PCM or 32-bit float), OGG Vorbis or MP3, at most 2 MiB
  and at most 15 seconds decoded. Nil/empty asks for the platform default
  notification sound. Sound files are content-addressed too.
- `ClickURL` is optional. A non-empty value must be an absolute URL with a
  scheme (at most 2048 bytes, no whitespace/control characters). `http` and
  `https` require a host. Custom app schemes such as `myapp://xyz` are
  accepted. `javascript:`, `data:`, `file:`, `vbscript:` and `intent:` are
  rejected. An invalid URL is logged as a warning and the notification is
  shown without a click action.
- `Show` returns `ErrInvalid` for bad input, `ErrUnsupported` when the host has
  no usable notification environment, `ErrPermissionDenied` / `ErrDisabled`
  when the OS refuses to show notifications, and a descriptive error for
  backend failures. Unsupported/failed attempts are also logged through the
  configured `Logger` as warnings (the GUI routes this to its logbook).

## Platform support

| Feature | Linux | Windows | Android |
|---|---|---|---|
| Title + message | Yes (`org.freedesktop.Notifications` D-Bus) | Yes (toast XML, `ToastGeneric`) | Yes (`BigTextStyle`) |
| Custom icon | Yes, absolute file path (`app_icon` + `image-path` hint) | Yes, `file:///` `appLogoOverride` | **Full color as large icon; status-bar small icon is a monochrome alpha silhouette** |
| Custom sound | Yes, played in-process (WAV/OGG/MP3) | Yes, played in-process (WAV/OGG/MP3) with a silent toast | Yes, per-sound notification channel with a stable `content://` URI |
| Click URL | Yes, `open` action + `ActionInvoked` signal, opened with `xdg-open` | Yes, protocol-activation `<action>` in the toast XML | Yes, `ACTION_VIEW` content intent (falls back to opening umbralink) |
| Headless client | Works when a user session/D-Bus and audio output are reachable; otherwise warns and returns `ErrUnsupported` | Works (PowerShell + Start Menu shortcut + audio) | Not shipped as headless; GUI APK only |

### Linux

- Uses the freedesktop notification daemon over the session D-Bus. There must
  be a running notification daemon (such as GNOME Shell, KDE Plasma, dunst or
  xfce4-notifyd). A headless client under systemd without a reachable desktop
  session bus/daemon logs a warning and returns `ErrUnsupported`.
- The icon is passed as both the `app_icon` argument and the `image-path`
  hint. How prominently it is displayed (header icon versus body image) varies
  by desktop environment.
- A configured `ClickURL` is passed as an `open` action (`Open` label). A
  single session-bus signal listener resolves the daemon's `ActionInvoked`
  signal back to the notification's URL and opens it with `xdg-open`;
  `NotificationClosed` drops the stored URL.
- **Sound is played by umbralink itself** via pure-Go `oto` (PulseAudio/PipeWire
  with ALSA fallback) and the notification is sent with `suppress-sound=true`.
  The optional `sound-file` D-Bus hint is not reliably implemented across
  daemons, so it is only used as a fallback when local playback cannot start.
  That failure is logged as a warning and the notification is still shown.
- Because the app plays the sound itself, desktop Do Not Disturb state is not
  automatically honoured for the sound. Notification display is still subject
  to the daemon/desktop settings.
- In a sandboxed Flatpak build direct D-Bus notification access may be
  restricted by the sandbox (the umbralink release artifacts are not Flatpak).

### Windows

- Toast notifications from an unpackaged desktop app require a Start Menu
  shortcut carrying a matching AppUserModelID (AUMID). On first use the core
  creates/updates `%APPDATA%\Microsoft\Windows\Start Menu\Programs\umbralink.lnk`
  with AUMID `io.umbralink` and the current executable as its target. Failure
  is logged as a warning. The toast may not display without it.
- Custom icons use `file:///...` with `placement="appLogoOverride"`, which is
  supported for desktop apps. Text is XML-escaped in Go. The toast XML is
  passed to a fixed PowerShell script through a temporary XML file and
  environment variables, never interpolated into script code.
- **Custom toast audio is not possible for an unpackaged Win32 app**: Microsoft
  only supports `ms-appx:///` and `ms-resource` audio sources for toast
  notifications, which require a packaged/MSIX app with package identity. The
  core therefore emits `<audio silent="true"/>` and plays the custom WAV/OGG/MP3
  in-process with pure-Go `oto`. If local playback fails it logs a warning and
  omits the silent override so the default Windows toast sound plays.
- Focus Assist / Do Not Disturb and per-app notification settings can suppress
  the toast. Windows may also suppress or defer notifications in full-screen
  apps. The in-process sound is not tied to Focus Assist.
- A configured `ClickURL` adds a protocol-activation `<action>` to the toast
  XML. Clicking the toast opens the URL with the OS default handler. Without a
  URL no action is emitted and the toast keeps its default behaviour.
- Windows 10/11 (`ToastGeneric`) is assumed.

### Android

- The Java bridge (`cmd/umbralink/android/NotificationReceiver.java`,
  `NotificationActivity.java`, `NotificationPoster.java`,
  `NotificationContentProvider.java`) posts notifications on the main thread
  with the full `android.*` method table. Go prepares files and dispatches an
  `io.umbralink.action.NOTIFY` broadcast through `internal/keepalive`. The
  broadcast receiver is preferred and an activity trampoline is the fallback
  when `Context.sendBroadcast` cannot be resolved on the attached JNI thread.
  The receiver writes a marker file so Go can log permission/disabled failures
  and return the matching error.
- **Small icon limitation:** Android's status-bar notification icon is always
  rendered as a tinted alpha silhouette. A full-color status-bar icon is not
  possible by OS design. The core generates a white alpha silhouette
  (`<hash>.small.png`) for the status bar (falling back to the umbralink mark's
  silhouette for opaque icons) and uses the original full-color PNG as the
  notification's large icon. Use a transparent-background PNG for a good
  silhouette.
- **Sound requires a notification channel** (Android 8/API 26+) and a channel's
  sound is immutable after creation. Each distinct custom sound therefore gets
  its own channel (`umbralink-sound-<first 8 hash chars>`). Changing a sound
  creates a new channel entry in Android settings. Old channels remain (the
  user may have customised them, so deleting them is avoided). On API < 26 the
  sound is set directly on the notification.
- The channel sound points at a stable content URI
  (`content://io.umbralink.notify/sound/<hash>.<ext>`) served by the exported
  read-only `NotificationContentProvider` from the app's private
  `files/umbralink-notify/sounds` directory. Only hash-named WAV/OGG/MP3 files
  in that directory can be served. Sound files are not pruned on Android so
  channel URIs stay valid across installs/updates.
- A configured `ClickURL` is threaded through `keepalive.Notify` as the `url`
  intent extra. `NotificationPoster` validates the scheme again and sets an
  `ACTION_VIEW` content intent, so tapping opens the URL with the default
  browser or a registered app for a custom scheme. With no URL (or a rejected
  one) the content intent still launches umbralink as before.
- Android 13+ requires the `POST_NOTIFICATIONS` runtime permission (already
  declared in the manifest). The existing notification-permission trampoline
  requests it for the foreground service, and a denied permission makes
  `Show` log a warning and return `ErrPermissionDenied`. If the user disabled
  notifications for umbralink, `Show` logs a warning and returns `ErrDisabled`.
- Android's notification channel sounds, Do Not Disturb and per-channel user
  settings are honoured by the OS.

## Service notifications

The client can broadcast a notification for one of its own services through
the local HTTP API action **`send-service-notification`** (documented in
`docs/HTTP-API.md`). The sender must present a valid access token, name a
service it actually provides, and may pass an optional
`optionalClientRestriction` list of recipient client names.

Transport flow:

1. The client sends `TypeServiceNotify` (`protocol.ServiceNotificationRequest`)
   to the server over its authenticated control stream.
2. The server validates the authenticated client owns the named service,
   message length, and restriction names. Each restricted client must be a
   configured client with access to the service. Duplicates and the owner
   itself are rejected. Empty/omitted restriction means every connected client
   with access.
3. The server replies `TypeServiceNotifyResult` (success or a stable error
   code) and sends `TypeServiceNotification` to each selected connected client
   that advertised the `service-notification` capability in its Hello. Older
   clients without the capability are skipped instead of receiving an unknown
   message type and disconnecting. The payload carries the service name
   (notification title), message, service icon (base64 PNG), the service
   sound configured in the server UI (`ServiceConfig.Sound`, base64
   WAV/OGG/MP3) and the optional service click URL
   (`ServiceConfig.NotificationURL`, `notification-url` in YAML). The server
   does not include sound bytes in the topology broadcast.
4. The receiving client's `internal/servicenotify.Manager` applies local
   preferences and then calls `internal/notify.Notifier.Show`:
   - per-service mute (Services tab -> Notifications), silently dropped;
   - sliding-window rate limit (Settings -> Notifications, default 10 per
     minute, configurable count and window in minutes; drops are logged);
   - sound precedence: local per-service override > local global custom
     sound > server-configured service sound > OS default;
   - invalid icons/sounds are logged and ignored (falling back to the default
     icon/sound).

**Notification click URL.** The server administrator can give a service a
`notification-url` (in `configuration.yml` or in the server web UI's service
dialog). When a notification for that service is clicked, the receiving client
opens the URL - an `https://` web page or a custom app scheme such as
`myapp://xyz`. The URL is server-admin-only: `send-service-notification` does
not accept or override it, so an API token holder cannot redirect recipients.
The same scheme policy (http/https and custom schemes. `javascript`, `data`,
`file`, `vbscript`, `intent` rejected) is enforced in config validation and
again on receiving clients. Without a configured URL notifications keep their
previous click behaviour.

The server web UI's service dialog uploads/clears the service notification
sound alongside the icon. `ServiceConfig.Sound` is validated with the same
WAV/OGG/MP3 limits (max 2 MiB decoded, 15 seconds). The Fyne client's
Settings -> Notifications section configures the global rate limit and a
global custom sound; every service row in the Services tab has a
Notifications button for muting that service and choosing a per-service sound
override. Both GUI and headless clients read the same `settings.json`, so
preferences apply to the headless client too when it shares the data
directory.

## Verification notes

- `go test ./internal/notify/... ./internal/servicenotify/...` covers
  validation, WAV/OGG/MP3 decoding, icon silhouettes, cache preparation,
  pruning, mute/rate-limit and sound precedence. Fixtures live in
  `internal/notify/testdata/`.
- `internal/server/notifications_live_test.go` covers the live end-to-end
  flow (service ownership, access, recipient restriction, payload icon/sound).
- Cross-compile checks: `GOOS=windows CGO_ENABLED=0 go test -c ./internal/notify`,
  `CGO_ENABLED=0 go build -tags nogui ./...`.
- Real Windows verification still needs a Windows machine (toast display,
  Start Menu shortcut/AUMID, custom icon, silent toast + sound. Focus Assist
  behaviour).
- Real Android verification needs a device/emulator (`build/build-android.sh`,
  then check notification icon/large icon, custom sound channel, permission
  denial, disabled-app warning and background posting).
