//go:build !nogui

package ui

import (
	_ "embed"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// Line Awesome (MIT, https://github.com/icons8/line-awesome) solid variants,
// used for every icon in the app: the tab bar, all action buttons, and the
// Fyne theme lookups (see the laThemeIcons map consumed by prismTheme.Icon in
// theme.go), so dialogs, pickers and entries show the same icon set. The SVGs
// carry no fill attribute, so wrapping them as themed resources makes Fyne
// render them in the current theme color (the tab renderer re-colors them to
// the primary color when their tab is selected).

//go:embed icons/server-solid.svg
var laServerSVG []byte

//go:embed icons/cogs-solid.svg
var laCogsSVG []byte

//go:embed icons/id-card-solid.svg
var laIDCardSVG []byte

//go:embed icons/plus-solid.svg
var laPlusSVG []byte

//go:embed icons/minus-solid.svg
var laMinusSVG []byte

//go:embed icons/copy-solid.svg
var laCopySVG []byte

//go:embed icons/qrcode-solid.svg
var laQRCodeSVG []byte

//go:embed icons/image-solid.svg
var laImageSVG []byte

//go:embed icons/play-solid.svg
var laPlaySVG []byte

//go:embed icons/stop-solid.svg
var laStopSVG []byte

//go:embed icons/edit-solid.svg
var laEditSVG []byte

//go:embed icons/trash-solid.svg
var laTrashSVG []byte

//go:embed icons/camera-solid.svg
var laCameraSVG []byte

//go:embed icons/moon-solid.svg
var laMoonSVG []byte

//go:embed icons/sun-solid.svg
var laSunSVG []byte

//go:embed icons/cog-solid.svg
var laCogSVG []byte

//go:embed icons/globe-solid.svg
var laGlobeSVG []byte

// myServicesSVG is the "My services" tab icon: the device's broadcast mark
// (a stylized "A" radiating signal arcs), provided by the user rather than
// from Line Awesome.
//
//go:embed icons/my-services-solid.svg
var myServicesSVG []byte

//go:embed icons/dot-solid.svg
var laDotSVG []byte

//go:embed icons/times-solid.svg
var laTimesSVG []byte

//go:embed icons/check-solid.svg
var laCheckSVG []byte

//go:embed icons/cut-solid.svg
var laCutSVG []byte

//go:embed icons/paste-solid.svg
var laPasteSVG []byte

//go:embed icons/eraser-solid.svg
var laEraserSVG []byte

//go:embed icons/undo-solid.svg
var laUndoSVG []byte

//go:embed icons/redo-solid.svg
var laRedoSVG []byte

//go:embed icons/save-solid.svg
var laSaveSVG []byte

//go:embed icons/print-solid.svg
var laPrintSVG []byte

//go:embed icons/info-circle-solid.svg
var laInfoCircleSVG []byte

//go:embed icons/exclamation-circle-solid.svg
var laExclamationCircleSVG []byte

//go:embed icons/exclamation-triangle-solid.svg
var laExclamationTriangleSVG []byte

//go:embed icons/question-circle-solid.svg
var laQuestionCircleSVG []byte

//go:embed icons/search-solid.svg
var laSearchSVG []byte

//go:embed icons/exchange-alt-solid.svg
var laExchangeAltSVG []byte

//go:embed icons/bars-solid.svg
var laBarsSVG []byte

//go:embed icons/chevron-down-solid.svg
var laChevronDownSVG []byte

//go:embed icons/chevron-up-solid.svg
var laChevronUpSVG []byte

//go:embed icons/ellipsis-h-solid.svg
var laEllipsisHSVG []byte

//go:embed icons/ellipsis-v-solid.svg
var laEllipsisVSVG []byte

//go:embed icons/file-solid.svg
var laFileSVG []byte

//go:embed icons/file-alt-solid.svg
var laFileAltSVG []byte

//go:embed icons/file-audio-solid.svg
var laFileAudioSVG []byte

//go:embed icons/file-image-solid.svg
var laFileImageSVG []byte

//go:embed icons/file-video-solid.svg
var laFileVideoSVG []byte

//go:embed icons/folder-solid.svg
var laFolderSVG []byte

//go:embed icons/folder-open-solid.svg
var laFolderOpenSVG []byte

//go:embed icons/folder-plus-solid.svg
var laFolderPlusSVG []byte

//go:embed icons/download-solid.svg
var laDownloadSVG []byte

//go:embed icons/upload-solid.svg
var laUploadSVG []byte

//go:embed icons/hdd-solid.svg
var laHddSVG []byte

//go:embed icons/desktop-solid.svg
var laDesktopSVG []byte

//go:embed icons/sync-alt-solid.svg
var laSyncAltSVG []byte

//go:embed icons/expand-arrows-alt-solid.svg
var laExpandArrowsAltSVG []byte

//go:embed icons/compress-arrows-alt-solid.svg
var laCompressArrowsAltSVG []byte

//go:embed icons/music-solid.svg
var laMusicSVG []byte

//go:embed icons/video-solid.svg
var laVideoSVG []byte

//go:embed icons/pause-solid.svg
var laPauseSVG []byte

//go:embed icons/step-forward-solid.svg
var laStepForwardSVG []byte

//go:embed icons/step-backward-solid.svg
var laStepBackwardSVG []byte

//go:embed icons/circle-solid.svg
var laCircleSolidSVG []byte

//go:embed icons/circle.svg
var laCircleSVG []byte

//go:embed icons/eye-solid.svg
var laEyeSVG []byte

//go:embed icons/eye-slash-solid.svg
var laEyeSlashSVG []byte

//go:embed icons/th-large-solid.svg
var laThLargeSVG []byte

//go:embed icons/list-solid.svg
var laListSVG []byte

//go:embed icons/home-solid.svg
var laHomeSVG []byte

//go:embed icons/user-solid.svg
var laUserSVG []byte

//go:embed icons/calendar-solid.svg
var laCalendarSVG []byte

//go:embed icons/sign-in-alt-solid.svg
var laSignInAltSVG []byte

//go:embed icons/sign-out-alt-solid.svg
var laSignOutAltSVG []byte

//go:embed icons/history-solid.svg
var laHistorySVG []byte

//go:embed icons/paperclip-solid.svg
var laPaperclipSVG []byte

//go:embed icons/pen-square-solid.svg
var laPenSquareSVG []byte

//go:embed icons/forward-solid.svg
var laForwardSVG []byte

//go:embed icons/reply-solid.svg
var laReplySVG []byte

//go:embed icons/reply-all-solid.svg
var laReplyAllSVG []byte

//go:embed icons/paper-plane-solid.svg
var laPaperPlaneSVG []byte

//go:embed icons/volume-up-solid.svg
var laVolumeUpSVG []byte

//go:embed icons/volume-down-solid.svg
var laVolumeDownSVG []byte

//go:embed icons/volume-mute-solid.svg
var laVolumeMuteSVG []byte

//go:embed icons/arrow-left-solid.svg
var laArrowLeftSVG []byte

//go:embed icons/arrow-right-solid.svg
var laArrowRightSVG []byte

//go:embed icons/caret-up-solid.svg
var laCaretUpSVG []byte

//go:embed icons/caret-down-solid.svg
var laCaretDownSVG []byte

//go:embed icons/square-solid.svg
var laSquareSolidSVG []byte

//go:embed icons/square.svg
var laSquareSVG []byte

// laIcon wraps an embedded Line Awesome SVG as a themed Fyne resource
// tinted with the foreground color.
func laIcon(name string, data []byte) fyne.Resource {
	return theme.NewColoredResource(
		fyne.NewStaticResource(name+".svg", data),
		theme.ColorNameForeground,
	)
}

// laServerIcon is the tab-bar icon for the Servers tab (server rack).
func laServerIcon() fyne.Resource { return laIcon("la-server", laServerSVG) }

// laServicesIcon is the tab-bar icon for the Services tab (gears).
func laServicesIcon() fyne.Resource { return laIcon("la-cogs", laCogsSVG) }

// laIdentityIcon is the tab-bar icon for the Identity tab (ID card).
func laIdentityIcon() fyne.Resource { return laIcon("la-id-card", laIDCardSVG) }

// laPlusIcon is the "add" action (servers, services, keypairs).
func laPlusIcon() fyne.Resource { return laIcon("la-plus", laPlusSVG) }

// laMinusIcon is the "remove" action.
func laMinusIcon() fyne.Resource { return laIcon("la-minus", laMinusSVG) }

// laCopyIcon is the "copy to clipboard" action.
func laCopyIcon() fyne.Resource { return laIcon("la-copy", laCopySVG) }

// laQRCodeIcon is the QR-code import action.
func laQRCodeIcon() fyne.Resource { return laIcon("la-qrcode", laQRCodeSVG) }

// laImageIcon is the "pick an image file" action.
func laImageIcon() fyne.Resource { return laIcon("la-image", laImageSVG) }

// laPlayIcon is the "connect / start" action.
func laPlayIcon() fyne.Resource { return laIcon("la-play", laPlaySVG) }

// laStopIcon is the "disconnect / stop" action.
func laStopIcon() fyne.Resource { return laIcon("la-stop", laStopSVG) }

// laEditIcon is the "edit" action.
func laEditIcon() fyne.Resource { return laIcon("la-edit", laEditSVG) }

// laTrashIcon is the "delete" action.
func laTrashIcon() fyne.Resource { return laIcon("la-trash", laTrashSVG) }

// laCameraIcon is the "capture from camera" action.
func laCameraIcon() fyne.Resource { return laIcon("la-camera", laCameraSVG) }

// laMoonIcon is the dark-mode state of the theme toggle.
func laMoonIcon() fyne.Resource { return laIcon("la-moon", laMoonSVG) }

// laSunIcon is the light-mode state of the theme toggle.
func laSunIcon() fyne.Resource { return laIcon("la-sun", laSunSVG) }

// laCogIcon is the Settings tab icon.
func laCogIcon() fyne.Resource { return laIcon("la-cog", laCogSVG) }

// laGlobeIcon is the "open in browser" action for an HTTP service.
func laGlobeIcon() fyne.Resource { return laIcon("la-globe", laGlobeSVG) }

//go:embed icons/external-link-alt-solid.svg
var laExternalLinkSVG []byte

// laExternalLinkIcon is the native service shortcut action.
func laExternalLinkIcon() fyne.Resource {
	return laIcon("la-external-link-alt", laExternalLinkSVG)
}

// laDotIcon is a filled status dot (peer online/offline, service status).
func laDotIcon() fyne.Resource { return laIcon("la-dot", laDotSVG) }

// laListIcon is the tab-bar icon for the Log tab (a list of lines).
func laListIcon() fyne.Resource { return laIcon("la-list", laListSVG) }

// myServicesIcon is the tab-bar icon for the "My services" tab (the
// device's broadcast mark).
func myServicesIcon() fyne.Resource { return laIcon("my-services", myServicesSVG) }

// laFileAudioIcon is used for choosing a notification sound.
func laFileAudioIcon() fyne.Resource { return laIcon("la-file-audio", laFileAudioSVG) }

// laVolumeUpIcon / laVolumeMuteIcon represent per-service notification state.
func laVolumeUpIcon() fyne.Resource   { return laIcon("la-volume-up", laVolumeUpSVG) }
func laVolumeMuteIcon() fyne.Resource { return laIcon("la-volume-mute", laVolumeMuteSVG) }

// laColoredIcon wraps an embedded SVG as an icon tinted with the given theme
// color (instead of the foreground), so a status dot or mark keeps its
// signal color in both dark and light mode.
func laColoredIcon(name string, data []byte, colorName fyne.ThemeColorName) *widget.Icon {
	return widget.NewIcon(theme.NewColoredResource(
		fyne.NewStaticResource(name+".svg", data),
		colorName,
	))
}

// laThemeIcons maps Fyne's theme icon names to Line Awesome SVGs so every
// icon Fyne draws itself (dialog buttons, form validation, file pickers,
// entries, scroll hints, …) matches the app's own Line Awesome buttons. Names
// not listed here fall back to the default Fyne icons.
var laThemeIcons = map[fyne.ThemeIconName][]byte{
	theme.IconNameAccount:            laUserSVG,
	theme.IconNameNavigateBack:       laArrowLeftSVG,
	theme.IconNameNavigateNext:       laArrowRightSVG,
	theme.IconNameMoveDown:           laCaretDownSVG,
	theme.IconNameMoveUp:             laCaretUpSVG,
	theme.IconNameArrowDropUp:        laChevronUpSVG,
	theme.IconNameArrowDropDown:      laChevronDownSVG,
	theme.IconNameBrokenImage:        laImageSVG,
	theme.IconNameCalendar:           laCalendarSVG,
	theme.IconNameCancel:             laTimesSVG,
	theme.IconNameCheckButton:        laSquareSVG,
	theme.IconNameCheckButtonChecked: laCheckSVG,
	theme.IconNameCheckButtonFill:    laSquareSolidSVG,
	theme.IconNameCheckButtonPartial: laMinusSVG,
	theme.IconNameColorAchromatic:    laSquareSolidSVG,
	theme.IconNameColorChromatic:     laPenSquareSVG,
	theme.IconNameColorPalette:       laPenSquareSVG,
	theme.IconNameComputer:           laDesktopSVG,
	theme.IconNameConfirm:            laCheckSVG,
	theme.IconNameContentAdd:         laPlusSVG,
	theme.IconNameContentClear:       laEraserSVG,
	theme.IconNameContentCopy:        laCopySVG,
	theme.IconNameContentCut:         laCutSVG,
	theme.IconNameContentPaste:       laPasteSVG,
	theme.IconNameContentRedo:        laRedoSVG,
	theme.IconNameContentRemove:      laMinusSVG,
	theme.IconNameContentUndo:        laUndoSVG,
	theme.IconNameDelete:             laTrashSVG,
	theme.IconNameDesktop:            laDesktopSVG,
	theme.IconNameDocument:           laFileAltSVG,
	theme.IconNameDocumentCreate:     laEditSVG,
	theme.IconNameDocumentPrint:      laPrintSVG,
	theme.IconNameDocumentSave:       laSaveSVG,
	theme.IconNameDownload:           laDownloadSVG,
	theme.IconNameError:              laExclamationCircleSVG,
	theme.IconNameFile:               laFileSVG,
	theme.IconNameFileApplication:    laFileSVG,
	theme.IconNameFileAudio:          laFileAudioSVG,
	theme.IconNameFileImage:          laFileImageSVG,
	theme.IconNameFileText:           laFileAltSVG,
	theme.IconNameFileVideo:          laFileVideoSVG,
	theme.IconNameFolder:             laFolderSVG,
	theme.IconNameFolderNew:          laFolderPlusSVG,
	theme.IconNameFolderOpen:         laFolderOpenSVG,
	theme.IconNameGrid:               laThLargeSVG,
	theme.IconNameHelp:               laQuestionCircleSVG,
	theme.IconNameHistory:            laHistorySVG,
	theme.IconNameHome:               laHomeSVG,
	theme.IconNameInfo:               laInfoCircleSVG,
	theme.IconNameList:               laListSVG,
	theme.IconNameLogin:              laSignInAltSVG,
	theme.IconNameLogout:             laSignOutAltSVG,
	theme.IconNameMailAttachment:     laPaperclipSVG,
	theme.IconNameMailCompose:        laPenSquareSVG,
	theme.IconNameMailForward:        laForwardSVG,
	theme.IconNameMailReply:          laReplySVG,
	theme.IconNameMailReplyAll:       laReplyAllSVG,
	theme.IconNameMailSend:           laPaperPlaneSVG,
	theme.IconNameMediaFastForward:   laStepForwardSVG,
	theme.IconNameMediaFastRewind:    laStepBackwardSVG,
	theme.IconNameMediaMusic:         laMusicSVG,
	theme.IconNameMediaPause:         laPauseSVG,
	theme.IconNameMediaPhoto:         laCameraSVG,
	theme.IconNameMediaPlay:          laPlaySVG,
	theme.IconNameMediaRecord:        laCircleSolidSVG,
	theme.IconNameMediaReplay:        laHistorySVG,
	theme.IconNameMediaSkipNext:      laStepForwardSVG,
	theme.IconNameMediaSkipPrevious:  laStepBackwardSVG,
	theme.IconNameMediaStop:          laStopSVG,
	theme.IconNameMediaVideo:         laVideoSVG,
	theme.IconNameMenu:               laBarsSVG,
	theme.IconNameMenuExpand:         laChevronDownSVG,
	theme.IconNameMoreHorizontal:     laEllipsisHSVG,
	theme.IconNameMoreVertical:       laEllipsisVSVG,
	theme.IconNameQuestion:           laQuestionCircleSVG,
	theme.IconNameRadioButton:        laCircleSVG,
	theme.IconNameRadioButtonChecked: laCircleSolidSVG,
	theme.IconNameRadioButtonFill:    laCircleSolidSVG,
	theme.IconNameSearch:             laSearchSVG,
	theme.IconNameSearchReplace:      laExchangeAltSVG,
	theme.IconNameSettings:           laCogSVG,
	theme.IconNameStorage:            laHddSVG,
	theme.IconNameUpload:             laUploadSVG,
	theme.IconNameViewFullScreen:     laExpandArrowsAltSVG,
	theme.IconNameViewRefresh:        laSyncAltSVG,
	theme.IconNameViewRestore:        laCompressArrowsAltSVG,
	theme.IconNameViewZoomFit:        laSearchSVG,
	theme.IconNameViewZoomIn:         laPlusSVG,
	theme.IconNameViewZoomOut:        laMinusSVG,
	theme.IconNameVisibility:         laEyeSVG,
	theme.IconNameVisibilityOff:      laEyeSlashSVG,
	theme.IconNameVolumeDown:         laVolumeDownSVG,
	theme.IconNameVolumeMute:         laVolumeMuteSVG,
	theme.IconNameVolumeUp:           laVolumeUpSVG,
	theme.IconNameWarning:            laExclamationTriangleSVG,
	theme.IconNameWindowClose:        laTimesSVG,
	theme.IconNameWindowMaximize:     laExpandArrowsAltSVG,
	theme.IconNameWindowMinimize:     laMinusSVG,
}
