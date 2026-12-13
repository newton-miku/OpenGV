package com.opengv.controller.ui

import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

/** Source compatibility shim; icon identifiers now resolve to original OpenGV vectors. */
@Deprecated("Use OgvIcons")
object UuIcons {
    val gestureDragMouse = OgvIcons.gestureDragMouse
    val gestureScale = OgvIcons.gestureScale
    val gestureScrollRoller = OgvIcons.gestureScrollRoller
    val icToolbarExitRemote24 = OgvIcons.icToolbarExitRemote24
    val icToolbarRotation = OgvIcons.icToolbarRotation
    val icToolbarAudioOn24 = OgvIcons.icToolbarAudioOn24
    val icToolbarAudioOff24 = OgvIcons.icToolbarAudioOff24
    val icToolbarMicrophoneDisable = OgvIcons.icToolbarMicrophoneDisable
    val icToolbarViewOnly24 = OgvIcons.icToolbarViewOnly24
    val icToolbarFloatwindow24 = OgvIcons.icToolbarFloatwindow24
    val icToolbarQuitFullScreen24 = OgvIcons.icToolbarQuitFullScreen24
    val icToolbarFullscreen24 = OgvIcons.icToolbarFullscreen24
    val icToolbarVkMode24 = OgvIcons.icToolbarVkMode24
    val icToolbarSwitchChannel24 = OgvIcons.icToolbarSwitchChannel24
    val icKeyboardEdit20 = OgvIcons.icKeyboardEdit20
    val icToolbarAdvancedOptions = OgvIcons.icToolbarAdvancedOptions
    val icToolbarMouse = OgvIcons.icToolbarMouse
    val icPointerLeftMouse = OgvIcons.icPointerLeftMouse
    val icToolbarDisplay24 = OgvIcons.icToolbarDisplay24
    val icToolbarSafety24 = OgvIcons.icToolbarSafety24
    val icToolbarAttachment24 = OgvIcons.icToolbarAttachment24
    val icToolbarMore24 = OgvIcons.icToolbarMore24
    val icToolbarWindows24 = OgvIcons.icToolbarWindows24
    val icToolbarMobileData = OgvIcons.icToolbarMobileData
    val icStatInfoSwitch24 = OgvIcons.icStatInfoSwitch24
    val icToolbarPrivacyScreen24 = OgvIcons.icToolbarPrivacyScreen24
    val icToolbarLock24 = OgvIcons.icToolbarLock24
    val icRemoteSyncClipboard = OgvIcons.icRemoteSyncClipboard
    val icFingerprint24 = OgvIcons.icFingerprint24
    val icToolbarLockDesktop24 = OgvIcons.icToolbarLockDesktop24
    val icToolbarAutoUnlock24 = OgvIcons.icToolbarAutoUnlock24
    val icToolbarNetwork24 = OgvIcons.icToolbarNetwork24
    val icToolbarGamepad = OgvIcons.icToolbarGamepad
    val icDeviceKeyboard = OgvIcons.icDeviceKeyboard
    val icDeviceMouse = OgvIcons.icDeviceMouse
    val icToolbarMicrophoneEnable = OgvIcons.icToolbarMicrophoneEnable
    val icToolFileTransfer = OgvIcons.icToolFileTransfer
    val icToolbarAnnotation24 = OgvIcons.icToolbarAnnotation24
    val icToolbarGestureGuide = OgvIcons.icToolbarGestureGuide
    val icToolbarHideToolbar24 = OgvIcons.icToolbarHideToolbar24
    val icRemoteMute = OgvIcons.icRemoteMute
    val icToolbarDuration = OgvIcons.icToolbarDuration
    val icToolbarTimedShutdown = OgvIcons.icToolbarTimedShutdown
    val icPointerRightMouse = OgvIcons.icPointerRightMouse
    val icKeyboardCollapse20 = OgvIcons.icKeyboardCollapse20
    val icKeyboardMore20 = OgvIcons.icKeyboardMore20
    val icKeyDel = OgvIcons.icKeyDel
    val icKeyEnter = OgvIcons.icKeyEnter
    val icKeyTop = OgvIcons.icKeyTop
    val icKeyBottom = OgvIcons.icKeyBottom
    val icKeyLeft = OgvIcons.icKeyLeft
    val icKeyRight = OgvIcons.icKeyRight
    val icPointerLeftSelected = OgvIcons.icPointerLeftSelected
    val icPointerRightSelected = OgvIcons.icPointerRightSelected
    val icPointerMiddleMouse = OgvIcons.icPointerMiddleMouse
    val icPointerMiddleSelected = OgvIcons.icPointerMiddleSelected
    val icPointerRollerSelected = OgvIcons.icPointerRollerSelected
    val icPointerRoller = OgvIcons.icPointerRoller
    val icToolbarControlCenter24 = OgvIcons.icToolbarControlCenter24
    val icToolbarDesktop24 = OgvIcons.icToolbarDesktop24
    val icToolbarKeyboard24 = OgvIcons.icToolbarKeyboard24
    val icHomeAllDevices = OgvIcons.icHomeAllDevices
    val icSearch20 = OgvIcons.icSearch20
    val icClearBlack20 = OgvIcons.icClearBlack20
    val emptyDeviceGuideComputer = OgvIcons.emptyDeviceGuideComputer
    val icDeviceTypeWinOnline = OgvIcons.icDeviceTypeWinOnline
    val icDeviceTypeWinOffline = OgvIcons.icDeviceTypeWinOffline
    val icHomeDeviceNormal = OgvIcons.icHomeDeviceNormal
    val icHomeDeviceSelected = OgvIcons.icHomeDeviceSelected
    val icHomeAssistNormal = OgvIcons.icHomeAssistNormal
    val icHomeAssistSelected = OgvIcons.icHomeAssistSelected
    val icHomeMineNormal = OgvIcons.icHomeMineNormal
    val icHomeMineSelected = OgvIcons.icHomeMineSelected
    val icHomeProfileAvatar = OgvIcons.icHomeProfileAvatar
    val icArrowRight16 = OgvIcons.icArrowRight16
    val icHomeProfileMsg = OgvIcons.icHomeProfileMsg
    val icHomeProfileSetting = OgvIcons.icHomeProfileSetting
    val icHomeProfileFeedback = OgvIcons.icHomeProfileFeedback
}

@Deprecated("Use OgvIcon")
@Composable
fun UuIcon(resId: Int, size: Dp = 24.dp, tint: Color? = Color.White, alpha: Float = 1f, modifier: Modifier = Modifier) {
    OgvIcon(resId, size, tint, alpha, modifier)
}
