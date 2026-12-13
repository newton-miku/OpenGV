package com.opengv.controller.ui

/** OpenGV-authored semantic vector glyphs. IDs are stable within this app, never Android resource IDs. */
enum class OgvGlyph(val id: Int) {
    HomeIdle(1),
    HomeActive(2),
    Cloud(3),
    AssistIdle(4),
    AssistActive(5),
    ProfileIdle(6),
    ProfileActive(7),
    DeviceOnline(8),
    DeviceOffline(9),
    Search(10),
    Clear(11),
    Arrow(12),
    Settings(13),
    Message(14),
    Support(15),
    Add(16),
    Control(17),
    Desktop(18),
    Keyboard(19),
    Mouse(20),
    File(21),
    Pen(22),
    WindowGrid(23),
    Rotate(24),
    Sound(25),
    Mute(26),
    Mic(27),
    Eye(28),
    PictureInPicture(29),
    Exit(30),
    EnterFullscreen(31),
    ExitFullscreen(32),
    Shield(33),
    Paperclip(34),
    More(35),
    Info(36),
    Clipboard(37),
    Fingerprint(38),
    Lock(39),
    Unlock(40),
    Network(41),
    Gamepad(42),
    Mobile(43),
    Swap(44),
    Clock(45),
    GestureGuide(46),
    Hide(47),
    MouseLeft(48),
    MouseRight(49),
    MouseMiddle(50),
    Roller(51),
    GestureDrag(52),
    GestureScale(53),
    GestureScroll(54),
    Backspace(55),
    Enter(56),
    ArrowUp(57),
    ArrowDown(58),
    ArrowLeft(59),
    ArrowRight(60),
    WindowsKey(61),
    Checkbox(62),
    Monitor(63),
    Volume(64),
    Shutdown(65),
    FileTransfer(66),
    Port(67),
    Reboot(68),
    Terminal(69),
    ChangeScreen(70),
    Touch(71),
    Check(72),
    Sleep(73),
    Expand(74),
    Collapse(75),
    Radio(76),
    Refresh(77),
    DeviceGuide(78),
    MouseLeftDown(79),
    MouseRightDown(80),
    MouseMiddleDown(81),
    RollerDown(82),
}

/** Semantic aliases for icons drawn by the app itself. */
object OgvIcons {
    val icToolbarExitRemote24 = OgvGlyph.Exit.id
    val icToolbarRotation = OgvGlyph.Rotate.id
    val icToolbarAudioOn24 = OgvGlyph.Sound.id
    val icToolbarAudioOff24 = OgvGlyph.Mute.id
    val icToolbarMicrophoneDisable = OgvGlyph.Mic.id
    val icToolbarViewOnly24 = OgvGlyph.Eye.id
    val icToolbarFloatwindow24 = OgvGlyph.PictureInPicture.id
    val icToolbarQuitFullScreen24 = OgvGlyph.ExitFullscreen.id
    val icToolbarFullscreen24 = OgvGlyph.EnterFullscreen.id
    val icToolbarVkMode24 = OgvGlyph.Gamepad.id
    val icToolbarSwitchChannel24 = OgvGlyph.Swap.id
    val icKeyboardEdit20 = OgvGlyph.Pen.id
    val icToolbarAdvancedOptions = OgvGlyph.More.id
    val icToolbarMouse = OgvGlyph.Mouse.id
    val icPointerLeftMouse = OgvGlyph.MouseLeft.id
    val icToolbarDisplay24 = OgvGlyph.Monitor.id
    val icToolbarSafety24 = OgvGlyph.Shield.id
    val icToolbarAttachment24 = OgvGlyph.Paperclip.id
    val icToolbarMore24 = OgvGlyph.More.id
    val icToolbarWindows24 = OgvGlyph.WindowGrid.id
    val icToolbarMobileData = OgvGlyph.Mobile.id
    val icStatInfoSwitch24 = OgvGlyph.Info.id
    val icToolbarPrivacyScreen24 = OgvGlyph.Eye.id
    val icToolbarLock24 = OgvGlyph.Lock.id
    val icRemoteSyncClipboard = OgvGlyph.Clipboard.id
    val icFingerprint24 = OgvGlyph.Fingerprint.id
    val icToolbarLockDesktop24 = OgvGlyph.Lock.id
    val icToolbarAutoUnlock24 = OgvGlyph.Unlock.id
    val icToolbarNetwork24 = OgvGlyph.Network.id
    val icToolbarGamepad = OgvGlyph.Gamepad.id
    val icDeviceKeyboard = OgvGlyph.Keyboard.id
    val icDeviceMouse = OgvGlyph.Mouse.id
    val icToolbarMicrophoneEnable = OgvGlyph.Mic.id
    val icToolFileTransfer = OgvGlyph.FileTransfer.id
    val icToolbarAnnotation24 = OgvGlyph.Pen.id
    val icToolbarGestureGuide = OgvGlyph.GestureGuide.id
    val icToolbarHideToolbar24 = OgvGlyph.Hide.id
    val icRemoteMute = OgvGlyph.Mute.id
    val icToolbarDuration = OgvGlyph.Clock.id
    val icToolbarTimedShutdown = OgvGlyph.Sleep.id
    val gestureDragMouse = OgvGlyph.GestureDrag.id
    val gestureScale = OgvGlyph.GestureScale.id
    val gestureScrollRoller = OgvGlyph.GestureScroll.id
    val icPointerRightMouse = OgvGlyph.MouseRight.id
    val icKeyboardCollapse20 = OgvGlyph.Collapse.id
    val icKeyboardMore20 = OgvGlyph.More.id
    val icKeyDel = OgvGlyph.Backspace.id
    val icKeyEnter = OgvGlyph.Enter.id
    val icKeyTop = OgvGlyph.ArrowUp.id
    val icKeyBottom = OgvGlyph.ArrowDown.id
    val icKeyLeft = OgvGlyph.ArrowLeft.id
    val icKeyRight = OgvGlyph.ArrowRight.id
    val icPointerLeftSelected = OgvGlyph.MouseLeftDown.id
    val icPointerRightSelected = OgvGlyph.MouseRightDown.id
    val icPointerMiddleMouse = OgvGlyph.MouseMiddle.id
    val icPointerMiddleSelected = OgvGlyph.MouseMiddleDown.id
    val icPointerRollerSelected = OgvGlyph.RollerDown.id
    val icPointerRoller = OgvGlyph.Roller.id
    val icToolbarControlCenter24 = OgvGlyph.Control.id
    val icToolbarDesktop24 = OgvGlyph.Desktop.id
    val icToolbarKeyboard24 = OgvGlyph.Keyboard.id
    val icHomeAllDevices = OgvGlyph.Cloud.id
    val icSearch20 = OgvGlyph.Search.id
    val icClearBlack20 = OgvGlyph.Clear.id
    val emptyDeviceGuideComputer = OgvGlyph.DeviceGuide.id
    val icDeviceTypeWinOnline = OgvGlyph.DeviceOnline.id
    val icDeviceTypeWinOffline = OgvGlyph.DeviceOffline.id
    val icHomeDeviceNormal = OgvGlyph.HomeIdle.id
    val icHomeDeviceSelected = OgvGlyph.HomeActive.id
    val icHomeAssistNormal = OgvGlyph.AssistIdle.id
    val icHomeAssistSelected = OgvGlyph.AssistActive.id
    val icHomeMineNormal = OgvGlyph.ProfileIdle.id
    val icHomeMineSelected = OgvGlyph.ProfileActive.id
    val icHomeProfileAvatar = OgvGlyph.ProfileIdle.id
    val icArrowRight16 = OgvGlyph.Arrow.id
    val icHomeProfileMsg = OgvGlyph.Message.id
    val icHomeProfileSetting = OgvGlyph.Settings.id
    val icHomeProfileFeedback = OgvGlyph.Support.id
    val icHomeProfileRefresh = OgvGlyph.Refresh.id
}
