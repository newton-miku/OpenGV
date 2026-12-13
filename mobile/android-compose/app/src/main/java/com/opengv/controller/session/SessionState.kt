package com.opengv.controller.session

/**
 * 与 internal/desktopcore 的 State 数值顺序一一对应。
 * 刻意不引用 gomobile 生成的 Bridge 常量：libgojni.so 缺失（ABI 不匹配）时
 * Bridge 类初始化会抛 UnsatisfiedLinkError，界面必须还能显示失败态而不是闪退。
 */
object SessionState {
    const val IDLE = 0
    const val DIALING = 1
    const val WAITING_CONSENT = 2
    const val STREAMING = 3
    const val INVALIDATED = 4
    const val FAILED = 5
    const val CLOSED = 6
}
