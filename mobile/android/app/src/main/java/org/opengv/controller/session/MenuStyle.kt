package org.opengv.controller.session

/**
 * §3.1 ScreenMenuToolbar 的显示档位，收敛到本阶段要的三项：格位内容仍由 [MenuMode] 决定，
 * 这里只决定静止时看得见多少。选中是幂等的：同一档位再选一次只收起浮层，不重排格位、不发边。
 */
internal enum class MenuStyle(
    val label: String,
    /** One short line the popup can print under the label. */
    val hint: String,
) {
    OPERATE("仅操作", "只留「操作」一格"),
    FULL("操作+菜单", "全部格位与置顶行"),
    HIDDEN("全部隐藏", "轻点画面或从屏幕左边缘、底边内滑再唤出");
}

/** Session-process memory of the chosen style, so a reconnect keeps the toolbar the user picked. */
internal object MenuPreference {
    var style: MenuStyle = MenuStyle.FULL
}
