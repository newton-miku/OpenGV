package org.opengv.controller.session

/**
 * The three phone-side input semantics of a session. They only disagree on how a
 * touch becomes a wire edge; the button/key plumbing stays one road
 * ([DesktopInput]) so switching semantics cannot fork the input path.
 *
 * - [POINTER] treats the whole phone screen as a trackpad: relative motion with a
 *   sensitivity and speed-based acceleration, tap = left click, two fingers =
 *   wheel. The wire only carries absolute points, so the cursor is virtualized.
 * - [DIRECT] maps the touch point straight onto the remote screen: tap = left
 *   click, long press = right click, two-finger pinch zooms the local view.
 * - [TABLET] maps absolutely too, tuned for large panels: sub-pixel motion plus a
 *   jitter dead zone keep the cursor still under a resting hand, and long press
 *   still right-clicks.
 */
internal enum class InputMode(
    val label: String,
    /** One short line the HUD can show without wrapping. */
    val hint: String,
    /** Fraction of a pointer-mode drag that the remote cursor travels. */
    val sensitivity: Float,
) {
    POINTER("指针", "拖动移动光标，轻点左键，双指滚动", 0.85f),
    DIRECT("直接触摸", "触点即落点，轻点左键，长按右键，双指缩放", 1f),
    TABLET("平板触控", "大屏精准落点，轻点左键，长按右键", 1f);

    /** Next mode in the declared order; re-applying a mode is always safe. */
    fun next(): InputMode {
        val all = values()
        return all[(ordinal + 1) % all.size]
    }
}

/**
 * Session-process memory: the chosen semantics and the last point the remote
 * cursor is believed to sit at. Pointer mode gets no cursor feedback from the
 * wire, so the most recent absolute landing (a direct/tablet tap, a mouse move)
 * is the best origin available; the middle of the screen is the honest fallback
 * when neither has happened yet.
 */
internal object InputPreference {
    var mode: InputMode = InputMode.POINTER
    var cursorX: Float = 32767.5f
    var cursorY: Float = 32767.5f
}